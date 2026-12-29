package wxbridge

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

func outputArchive(t *testing.T, kind string) Attachment {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	names := []string{"notes.txt"}
	if kind != "zip" {
		dir := map[string]string{"docx": "word", "xlsx": "xl", "pptx": "ppt"}[kind]
		names = []string{"[Content_Types].xml", dir + "/entry.xml"}
	}
	for _, name := range names {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte("synthetic")); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return Attachment{Name: "样本." + kind, Data: out.Bytes()}
}

func TestOutboundExplicitRequestRechecksAndBindsRecipient(t *testing.T) {
	for _, kind := range []string{"docx", "pptx", "xlsx", "zip"} {
		t.Run(kind, func(t *testing.T) {
			file := outputArchive(t, kind)
			o := NewOutbound(true)
			for _, how := range []string{"auto", "mention"} {
				d := o.Check(epoch, "甲", how, file)
				if d.Status != "offered" || d.ID != "" || d.Reason != "confirmation" {
					t.Fatal(d)
				}
			}
			changed := Attachment{Name: file.Name, Data: []byte("new data")}
			if d := o.Get(epoch, "甲", file.Name, []Attachment{changed}); d.Status != "held" || d.ID != "" {
				t.Fatal(d)
			}
			d := o.Get(epoch, "甲", file.Name, []Attachment{file})
			if d.Status != "queued" || d.ID == "" || d.Size != len(file.Data) || d.Media != "file" {
				t.Fatal(d)
			}
			original := bytes.Clone(file.Data)
			file.Data[0] ^= 1
			if _, ok := o.Take(epoch, "乙", d.ID); ok || o.Cancel("乙", d.ID) {
				t.Fatal("wrong recipient consumed file")
			}
			got, ok := o.Take(epoch, "甲", d.ID)
			if !ok || got.Name != file.Name || !bytes.Equal(got.Data, original) {
				t.Fatal("snapshot changed")
			}
			if _, ok := o.Take(epoch, "甲", d.ID); ok {
				t.Fatal("replay")
			}
		})
	}
}

func TestOutboundHeldNoBytes(t *testing.T) {
	o := NewOutbound(true)
	cases := []struct{ name, text, want string }{
		{"../notes.txt", "body", "name"}, {"dir\\notes.md", "body", "name"}, {".private.txt", "body", "name"},
		{"key.PEm", "body", "name"}, {"id_demo.txt", "body", "name"}, {"credential-note.txt", "body", "name"},
		{"\n.md", "test", "name"}, {strings.Repeat("长", 67) + ".txt", "x", "name"},
		{"报告.txt", "", "empty"}, {"报告.md", "\x00\x01", "type"}, {"报告.txt", "%PDF-fixture", "name-ext-mismatch"},
		{"伪装.pdf", "text", "name-ext-mismatch"}, {"报告.zip", "PK\x03\x04", "type"}, {"abc", "text", "name-ext-mismatch"},
		{"报告.txt", "密码为合成测试值", "secret"}, {"配置.json", `{"password":"synthetic-fixture"}`, "secret"},
		{"日志.log", "api_key = demonstration-only", "secret"}, {"日志.csv", "orca://invalid.local/synthetic", "secret"},
	}
	for _, tc := range cases {
		for _, how := range []string{"auto", "get", "mention"} {
			d := o.Check(epoch, "甲", how, Attachment{Name: tc.name, Data: []byte(tc.text)})
			if d.Status != "held" || d.Reason != tc.want || d.ID != "" {
				t.Fatalf("%q: %+v", tc.name, d)
			}
			raw, _ := json.Marshal(d)
			if tc.want == "name" && d.Name != "" || tc.want == "secret" && bytes.Contains(raw, []byte(tc.text)) {
				t.Fatal("sensitive metadata exposed")
			}
		}
	}
	if len(o.pending) != 0 {
		t.Fatal("held bytes retained")
	}
	for _, text := range []string{"token: 123456789", "password=****", "普通中文", "token: <placeholder>"} {
		d := o.Check(epoch, "甲", "get", Attachment{Name: "a.md", Data: []byte(text)})
		if d.Status != "queued" {
			t.Fatal(d)
		}
	}
}

func TestOutboundMediaAndSize(t *testing.T) {
	o := NewOutbound(true)
	for _, tc := range []struct{ name, header, media string }{
		{"a.JpEg", "\xff\xd8\xff", "image"}, {"a.PNG", "\x89PNG\r\n\x1a\n", "image"},
		{"a.gif", "GIF89a", "file"}, {"a.webp", "RIFF0000WEBP", "image"}, {"r.pdf", "%PDF-", "file"},
	} {
		d := o.Check(epoch, "甲", "get", Attachment{Name: tc.name, Data: []byte(tc.header)})
		if d.Status != "queued" || d.Media != tc.media {
			t.Fatal(d)
		}
	}
	data := make([]byte, (20<<20)+1)
	copy(data, "GIF89a")
	for _, n := range []int{(10 << 20) + 1, len(data)} {
		if d := o.Check(epoch, "甲", "get", Attachment{Name: "large.gif", Data: data[:n]}); d.Reason != "too-big" {
			t.Fatal(d)
		}
	}
}

func TestOutboundExpiryAndDedupe(t *testing.T) {
	o := NewOutbound(false)
	file := Attachment{Name: "demo.txt", Data: []byte("合成文字")}
	if d := o.Check(epoch, "甲", "auto", file); d.Status != "offered" || d.Reason != "manual" {
		t.Fatal(d)
	}
	if d := o.Check(epoch, "甲", "confirm", file); d.Status != "drop" || d.Reason != "invalid-request" {
		t.Fatal(d)
	}
	if d := o.Check(epoch, "", "get", file); d.Reason != "invalid-peer" {
		t.Fatal(d)
	}
	d := o.Check(epoch, "甲", "get", file)
	if !o.Cancel("甲", d.ID) || o.Cancel("甲", d.ID) {
		t.Fatal("cancel not one-shot")
	}
	if _, ok := o.Take(epoch, "甲", d.ID); ok {
		t.Fatal("cancelled")
	}
	o = NewOutbound(true)
	queue := func(now time.Time, peer, how string) FileDecision { return o.Check(now, peer, how, file) }
	first := queue(epoch, "甲", "auto")
	if first.Status != "queued" || queue(epoch, "甲", "auto").Reason != "duplicate" {
		t.Fatal(first)
	}
	if queue(epoch.Add(599*time.Second), "甲", "mention").Reason != "duplicate" {
		t.Fatal("early repetition")
	}
	other := queue(epoch, "乙", "mention")
	if other.Status != "queued" {
		t.Fatal(other)
	}
	if queue(epoch.Add(10*time.Minute), "甲", "mention").Status != "queued" {
		t.Fatal("mention remained suppressed")
	}
	if o.Revoke("甲") != 2 || o.Revoke("甲") != 0 {
		t.Fatal("withdrawal")
	}
	if _, ok := o.Take(epoch, "甲", first.ID); ok {
		t.Fatal("revoked")
	}
	if o.Expire(epoch.Add(24*time.Hour)) != 0 || o.Expire(epoch.Add(24*time.Hour+1)) != 1 {
		t.Fatal("24 hour boundary")
	}
	if _, ok := o.Take(epoch, "乙", other.ID); ok {
		t.Fatal("expired")
	}
	file.Data = []byte("change")
	if queue(epoch, "甲", "auto").Status != "queued" {
		t.Fatal("new content suppressed")
	}
}

func TestOutboundGetAndMentions(t *testing.T) {
	o := NewOutbound(true)
	var files []Attachment
	for _, name := range []string{"摘要.txt", "word.md", "Word.md", "word.md.txt", "new.txt"} {
		files = append(files, Attachment{Name: name, Data: []byte("样本")})
	}
	get := func(name string) FileDecision { return o.Get(epoch, "甲", name, files) }
	if d := get(""); d.Reason != "list" || len(d.Choices) != 5 {
		t.Fatal(d)
	}
	if d := get("WORD.md"); d.Reason != "ambiguous" || len(d.Choices) != 2 {
		t.Fatal(d)
	}
	if d := get("missing"); d.Reason != "not-found" {
		t.Fatal(d)
	}
	for q, want := range map[string]string{"摘要": "摘要.txt", "word.md": "word.md", "NEW.TXT": "new.txt"} {
		if d := get(q); d.Name != want || d.Status != "queued" {
			t.Fatal(d)
		}
	}
	out := o.Mentions(epoch, "乙", "layout/new.txt out/word.md.txt data/transfer/out/%E6%91%98%E8%A6%81.txt out/word.md.txt transfer/out/no.txt", files)
	if len(out) != 3 || out[0].Name != "word.md.txt" || out[1].Name != "摘要.txt" || out[2].Reason != "not-found" {
		t.Fatal(out)
	}
	out = o.Mentions(epoch, "甲", "out/a out/word.md out/Word.md out/摘\n要.txt out/new.txt", files)
	if len(out) != 1 || out[0].Reason != "many" || len(out[0].Choices) != 4 {
		t.Fatal(out)
	}
}

func TestOutboundOnlyOneConsumer(t *testing.T) {
	o := NewOutbound(true)
	d := o.Check(epoch, "甲", "auto", Attachment{Name: "test.txt", Data: []byte("a")})
	var wg sync.WaitGroup
	done := make(chan bool, 16)
	for range 16 {
		wg.Go(func() { _, ok := o.Take(epoch, "甲", d.ID); done <- ok })
	}
	wg.Wait()
	close(done)
	winners := 0
	for ok := range done {
		if ok {
			winners++
		}
	}
	if winners != 1 {
		t.Fatal(winners)
	}
}

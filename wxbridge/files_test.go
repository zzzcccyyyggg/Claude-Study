package wxbridge

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func fileEvent(name, content string) Event {
	e := direct("")
	e.Attachment = &Attachment{Name: name, Data: []byte(content)}
	return e
}

func TestBatchBytesTimingAndTarget(t *testing.T) {
	b := testBridge(t)
	if r := b.Handle(epoch, direct("立即")); r.Body != "立即" {
		t.Fatal(r)
	}
	input := fileEvent("微信 笔记 1.TXT", "保留字节\n")
	if r := b.Handle(epoch, input); r.Action != "buffer" || r.Body != "" {
		t.Fatal(r)
	}
	input.Attachment.Data[0] = 0
	if len(b.Flush(epoch.Add(10*time.Second), false)) != 0 {
		t.Fatal("file expired at inclusive boundary")
	}
	now := epoch.Add(10 * time.Second)
	if r := b.Handle(now, direct("@codex 阅读")); r.Action != "buffer" {
		t.Fatal(r)
	}
	if r := b.Handle(now, direct("@claude 再看")); r.Action != "buffer" {
		t.Fatal(r)
	}
	if len(b.Flush(now.Add(3*time.Second), false)) != 0 {
		t.Fatal("caption expired early")
	}
	out := b.Flush(now.Add(3*time.Second+1), false)
	if len(out) != 1 || out[0].Body != "阅读\n再看 data/transfer/in/笔记_1.txt" || out[0].Thread != "ext-codex" || len(out[0].Attachments) != 1 || string(out[0].Attachments[0].Data) != "保留字节\n" {
		t.Fatal(out)
	}
	if len(b.Flush(now, true)) != 0 {
		t.Fatal("batch replayed")
	}
	b.Handle(now, fileEvent("笔记_1.txt", "another"))
	if r := b.Handle(now, direct("/状态")); r.Command != "status" || len(r.Before) != 1 || r.Before[0].Body != "@data/transfer/in/笔记_1-2.txt" {
		t.Fatal(r)
	}
}

func TestBatchBoundariesAndCollisions(t *testing.T) {
	b := testBridge(t)
	for i := 1; i <= 10; i++ {
		r := b.Handle(epoch, fileEvent("same.md", fmt.Sprint(i)))
		if i == 6 && (len(r.Before) != 1 || len(r.Before[0].Attachments) != 5) {
			t.Fatal(r)
		}
		if i == 10 && r.Reason != "name-taken" || i < 10 && r.Action != "buffer" {
			t.Fatal(r)
		}
	}
	b.SetMode("manual", 1)
	if len(b.Flush(epoch, true)) != 0 {
		t.Fatal("sent while paused")
	}
	b.SetMode("auto", 2)
	if out := b.Flush(epoch, true); len(out) != 1 || len(out[0].Attachments) != 4 || out[0].Attachments[3].Name != "same-9.md" {
		t.Fatal(out)
	}
	b.Handle(epoch, fileEvent("same.md", "1"))
	r := b.Handle(epoch.Add(11*time.Second), direct("新的请求"))
	if len(r.Before) != 1 || r.Before[0].Attachments[0].Name != "same.md" || r.Body != "新的请求" {
		t.Fatal(r)
	}
	b.Handle(epoch, fileEvent("a.txt", "xyz"))
	for n := 10; n < 60; n += 2 {
		b.Handle(epoch.Add(time.Duration(n)*time.Second), direct("说明"))
	}
	if len(b.Flush(epoch.Add(time.Minute), false)) != 1 {
		t.Fatal("hard deadline ignored")
	}
}

func TestAttachmentValidation(t *testing.T) {
	b := testBridge(t)
	for _, tc := range []struct{ name, body, reason string }{
		{"empty.txt", "", "empty"}, {"x.pdf", "plaintext", "name-ext-mismatch"}, {"file.txt", "bad\x00", "type"},
		{"../escape.md", "x", "name"}, {"x.bin", "%PDF-1.4", "name-ext-mismatch"}, {"", "text", "type"},
		{"x.png", "\x89PNG\r\n\x1a\n", "image"}, {"oops.zip", "PK\x03\x04", "type"},
	} {
		if r := b.Handle(epoch, fileEvent(tc.name, tc.body)); r.Reason != tc.reason || r.Action != "reply" {
			t.Fatal(tc, r)
		}
	}
	g := room("")
	g.Attachment = &Attachment{Name: "文本.txt", Data: []byte("foo")}
	if r := b.Handle(epoch, g); r.Reason != "group-media" {
		t.Fatal(r)
	}
	if out := b.Flush(epoch, true); len(out) != 0 {
		t.Fatal(out)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	if r := b.Handle(epoch, fileEvent("", buf.String())); r.Action != "buffer" {
		t.Fatal(r)
	}
	buf.Reset()
	z := zip.NewWriter(&buf)
	for _, name := range []string{"[Content_Types].xml", "word/document.xml"} {
		if _, err := z.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if r := b.Handle(epoch, fileEvent("报告.docx", buf.String())); r.Action != "buffer" {
		t.Fatal(r)
	}
	if r := b.Handle(epoch, fileEvent(strings.Repeat("长", 60)+".txt", "text")); r.Action != "buffer" {
		t.Fatal(r)
	}
	out := b.Flush(epoch, true)
	if len(out) != 1 || len(out[0].Attachments) != 3 {
		t.Fatal(out)
	}
	files := out[0].Attachments
	img, err := png.Decode(bytes.NewReader(files[0].Data))
	if err != nil || img.Bounds().Dx() != 3 || !strings.HasPrefix(files[0].Name, "img-") {
		t.Fatal(err)
	}
	if !bytes.Equal(files[1].Data, buf.Bytes()) || len(files[2].Name) > 120 || !utf8.ValidString(files[2].Name) {
		t.Fatal("damaged attachment")
	}
}

func TestObserveScreenDedup(t *testing.T) {
	b := testBridge(t)
	previous := []Event{direct("第一条"), direct("abcdefghij"), direct("重复")}
	if how, out := b.Observe(epoch, "主控", previous); how != "first" || len(out) != 0 {
		t.Fatal(how, out)
	}
	next := []Event{direct("被裁切"), direct("abcdefghiJ"), direct("重复"), direct("重复"), direct("真新")}
	if how, out := b.Observe(epoch, "主控", next); how != "overlap" || len(out) != 2 || out[0].Body != "重复" || out[1].Body != "真新" {
		t.Fatal(how, out)
	}
	if _, out := b.Observe(epoch, "主控", next); len(out) != 0 {
		t.Fatal(out)
	}
	if how, out := b.Observe(epoch, "主控", []Event{direct("整屏变化"), direct("有遗漏")}); how != "lost" || len(out) != 1 || out[0].Reason != "lost-alignment" {
		t.Fatal(how, out)
	}
	b.Observe(epoch, "项目组(4)", []Event{room("无关闲聊")})
	if how, out := b.Observe(epoch, "项目组(4)", []Event{room("@助手 新消息")}); how != "lost" || len(out) != 1 || out[0].Body != "张三：新消息" {
		t.Fatal(how, out)
	}
	b.Observe(epoch, "Me", nil)
	if how, out := b.Observe(epoch, "Me", []Event{direct("新窗口")}); how != "empty" || len(out) != 1 {
		t.Fatal(how, out)
	}
}

package wxbridge

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPeerBatchPendingOwners(t *testing.T) {
	b := testBridge(t)
	at := epoch.Add(123456789 * time.Nanosecond)
	e := room("")
	e.OCR = "@助手 确认来源"
	if r := b.HandleSelected(at, e); r.Reason != "pending" || r.ReplyTo != "主控" {
		t.Fatal(r)
	}
	raw, ok := b.ExportPending("主控", false, at)
	if !ok || string(raw) != `{"text":"张三：确认来源","target":null,"at":1700000000.123456789,"group":"项目组","sender":"张三"}` {
		t.Fatalf("unexpected pending: %s", raw)
	}
	for _, v := range []struct {
		title string
		group bool
	}{
		{"项目组", true}, {"主控", true}, {"Me", false}, {"主控 ", false}, {"项目组（3）", true}, {"王控", false},
	} {
		if b.LoadPending(v.title, v.group, at, raw) {
			t.Fatal("cross-owner load", v)
		}
	}
	if val, ok := b.ExportPending("项目组", true, at); !ok || string(val) != "null" {
		t.Fatal("group owns confirmation")
	}
	if _, ok := b.ExportPending("项目组(3)", true, at); ok {
		t.Fatal("OCR title used as storage key")
	}
	later := at.Add(10*time.Minute - time.Nanosecond)
	transfer := testBridge(t)
	if !transfer.LoadPending("主控", false, later, raw) {
		t.Fatal("valid confirmation refused")
	}
	raw[0] = '!'
	if r := transfer.HandleSelected(later, direct("/确认")); r.Action != "forward" || r.Thread != "ext-codex-g1" || r.Sender != "张三" || r.Body != "张三：确认来源" {
		t.Fatal(r)
	}
	if got, ok := transfer.ExportPending("主控", false, later); !ok || string(got) != "null" {
		t.Fatal("confirmation was not consumed")
	}
	if got, ok := b.ExportPending("主控", false, later.Add(time.Nanosecond)); !ok || string(got) != "null" {
		t.Fatal("exact TTL boundary")
	}
}

func TestPeerBatchPendingValidation(t *testing.T) {
	b := testBridge(t)
	const valid = `{"text":"/暂停","target":"codex","at":1700000000}`
	if !b.LoadPending("主控", false, epoch, []byte(valid)) {
		t.Fatal("pending rejected")
	}
	for _, s := range []string{
		"", "{}", "[]", "NULL", "null false", valid + "{}", `{"text":"x","target":"fail","at":1}`,
		`{"text":"x","target":null,"at":1}`, `{"text":"x","target":"codex","at":null}`,
		`{"text":"x","target":"codex","at":1700000000.1}`, `{"text":"x","target":"codex","at":"1"}`,
		`{"text":"x","target":"codex","at":-1}`, `{"text":"x","target":"codex","at":1,"at":2}`,
		`{"text":"x","target":"codex","at":1,"sender":"x"}`, `{"text":"x","Target":"codex","at":1}`,
		`{"text":"张三：内容","target":null,"at":1,"group":"项目组","sender":"陌生人"}`,
		`{"text":"李四：内容","target":null,"at":1,"group":"项目组","sender":"张三"}`,
		`{"text":"张三：内容","target":"claude","at":1,"group":"项目组","sender":"张三"}`,
		`{"text":"张三：内容","target":null,"at":1,"group":"项目组(3)","sender":"张三"}`,
	} {
		if b.LoadPending("主控", false, epoch, []byte(s)) {
			t.Fatal("accepted", s)
		}
		got, ok := b.ExportPending("主控", false, epoch)
		if !ok || string(got) != valid {
			t.Fatal("invalid import wiped slot")
		}
	}
	if r := b.HandleSelected(epoch, direct("确认")); r.Agent != "codex" || r.Body != "/暂停" || b.Mode() != "auto" {
		t.Fatal(r)
	}
	for _, empty := range []string{"null", `{"text":"旧的","target":"claude","at":1699999400}`} {
		if !b.LoadPending("主控", false, epoch, []byte(valid)) || !b.LoadPending("主控", false, epoch, []byte(empty)) {
			t.Fatal(empty)
		}
		if r := b.HandleSelected(epoch, direct("/确认")); r.Action != "reply" || r.Body != "" {
			t.Fatal("stale pending", r)
		}
	}
}

func TestPeerBatchRoundTrip(t *testing.T) {
	b := testBridge(t)
	s := &syntheticIntake{now: epoch}
	b.SetIntake(s)
	seq := []Event{fileEvent("一.txt", "one"), direct("@claude 第一句"), fileEvent("二.md", "two"), direct("@codex 第二句"), fileEvent("一.txt", "one")}
	for i, ev := range seq {
		if r := b.HandleSelected(epoch.Add(time.Duration(i)*time.Second), ev); r.Action != "buffer" {
			t.Fatal(i, r)
		}
	}
	raw, ok := b.ExportBatch("主控", false)
	if !ok || string(raw) != `{"items":[{"kind":"file","name":"一.txt"},{"kind":"text","target":"claude","text":"第一句"},{"kind":"file","name":"二.md"},{"kind":"text","target":"codex","text":"第二句"},{"kind":"file","name":"一.txt"}],"started":1700000000,"last":1700000004,"until":1700000014}` {
		t.Fatalf("unexpected batch: %s", raw)
	}
	names, ok := BatchNames(raw)
	if !ok || !slices.Equal(names, []string{"一.txt", "二.md", "一.txt"}) {
		t.Fatal(names)
	}
	files, ok := b.ExportBatchFiles("主控", false)
	if !ok || len(files) != 3 {
		t.Fatal("missing attachments")
	}
	dst := testBridge(t)
	if !dst.LoadBatch("主控", false, raw, files) || !dst.HasStagedBatch() {
		t.Fatal("restore failed")
	}
	raw[0] = '!'
	files[0].Data[0] = 'x'
	if string(files[2].Data) != "one" {
		t.Fatal("duplicate fields aliased")
	}
	orig, _ := b.ExportBatchFiles("主控", false)
	if string(orig[0].Data) != "one" {
		t.Fatal("export leaked attachment alias")
	}
	if rows := dst.Flush(epoch.Add(14*time.Second), false); len(rows) != 0 {
		t.Fatal("strict until")
	}
	rows := dst.Flush(epoch.Add(14*time.Second+time.Nanosecond), false)
	if len(rows) != 1 || rows[0].Body != "第一句\n第二句 @data/transfer/in/一.txt @data/transfer/in/二.md @data/transfer/in/一.txt" ||
		rows[0].Agent != "claude" || !slices.Equal(rows[0].Staged, []bool{true, true, true}) || string(rows[0].Attachments[0].Data) != "one" {
		t.Fatal(rows)
	}
	if got, ok := dst.ExportBatch("主控", false); !ok || string(got) != "{}" || dst.HasStagedBatch() {
		t.Fatal("flushed batch retained")
	}
}

func TestPeerBatchValidation(t *testing.T) {
	b := testBridge(t)
	const valid = `{"items":[{"kind":"file","name":"x.txt"}],"started":1700000000,"last":1700000000.5}`
	x := Attachment{Name: "x.txt", Data: []byte("correct")}
	files := []Attachment{x}
	load := func(raw string, fs []Attachment) bool { return b.LoadBatch("主控", false, []byte(raw), fs) }
	if !load(valid, files) {
		t.Fatal("compatibility record without deadline")
	}
	original, _ := b.ExportBatch("主控", false)
	if !bytes.Contains(original, []byte(`"until":1700000010.5`)) {
		t.Fatal("missing default deadline")
	}
	for _, s := range []string{"", "[]", "null", "!", "{}",
		strings.Replace(valid, "x.txt", "../x.txt", 1), strings.Replace(valid, "x.txt", "a b.txt", 1),
		strings.Replace(valid, `"name"`, `"Name"`, 1), strings.Replace(valid, `"kind":"file"`, `"kind":"file","kind":"file"`, 1),
		strings.Replace(valid, `"kind":"file"`, `"kind":"file","data":"extra"`, 1),
		strings.Replace(valid, "1700000000.5", "1699999999", 1), strings.Replace(valid, "1700000000.5", "1700000060", 1),
		strings.Replace(valid, "1700000000.5", `1700000000.5,"until":1700000010.6`, 1),
		strings.Replace(valid, "1700000000.5", `1700000000.5,"Until":1700000001`, 1),
		strings.Replace(valid, "]", `,{"kind":"text","target":"other","text":"内容"}]`, 1),
		strings.Replace(valid, "1700000000.5", "1e700", 1),
	} {
		if load(s, files) {
			t.Fatal("accepted", s)
		}
	}
	for _, fs := range [][]Attachment{nil, {x, x}, {{Name: x.Name}}, {{Name: "y.txt", Data: x.Data}}, {{Name: x.Name, Data: []byte("%PDF-1.4")}}} {
		if load(valid, fs) {
			t.Fatal("wrong files", fs)
		}
	}
	duplicate := strings.Replace(valid, "]", `,{"kind":"file","name":"x.txt"}]`, 1)
	if load(duplicate, []Attachment{x, {Name: x.Name, Data: []byte("different")}}) {
		t.Fatal("conflicting content")
	}
	six := strings.Replace(valid, "]", strings.Repeat(`,{"kind":"file","name":"x.txt"}`, 5)+"]", 1)
	if _, ok := BatchNames([]byte(six)); ok {
		t.Fatal("six references")
	}
	if b.LoadBatch("项目组", true, []byte(valid), files) || b.LoadBatch("主控", true, []byte(valid), files) {
		t.Fatal("group batch")
	}
	if _, ok := b.ExportBatchFiles("主控 ", false); ok {
		t.Fatal("fuzzy owner")
	}
	if got, _ := b.ExportBatch("主控", false); !bytes.Equal(got, original) {
		t.Fatal("error modified state")
	}
	if !load("{}", nil) || b.HasStagedBatch() {
		t.Fatal("clear")
	}
	if got, ok := b.ExportBatchFiles("项目组", true); !ok || got == nil || len(got) > 0 {
		t.Fatal("empty group")
	}
	if !b.LoadBatch("项目组", true, []byte("{}"), nil) {
		t.Fatal("empty group batch")
	}
	b.HandleSelected(epoch, fileEvent("a.txt", "not committed"))
	if _, ok := b.ExportBatchFiles("主控", false); ok {
		t.Fatal("non-staged attachment exported")
	}
	if _, ok := b.ExportBatch("主控", false); ok {
		t.Fatal("non-staged batch exported")
	}
}

func TestPeerBatchNonMonotonicTimeAndHold(t *testing.T) {
	b := testBridge(t)
	s := &syntheticIntake{now: epoch.Add(5 * time.Second)}
	b.SetIntake(s)
	if r := b.HandleSelected(epoch, fileEvent("a.txt", "sample")); r.Action != "buffer" {
		t.Fatal(r)
	}
	b.HandleSelected(epoch.Add(time.Second), direct("@codex 说明"))
	raw, _ := b.ExportBatch("主控", false)
	if !bytes.Contains(raw, []byte(`"started":1700000005,"last":1700000005,"until":1700000004`)) {
		t.Fatal(string(raw))
	}
	files, _ := b.ExportBatchFiles("主控", false)
	c := testBridge(t)
	if !c.LoadBatch("主控", false, raw, files) {
		t.Fatal("backdated caption refused")
	}
	if got := c.FlushPending(epoch.Add(64*time.Second), false, true); len(got) > 0 {
		t.Fatal("hold")
	}
	if got := c.FlushPending(epoch.Add(65*time.Second), false, true); len(got) != 1 || got[0].Body != "说明 data/transfer/in/a.txt" {
		t.Fatal(got)
	}
}

func TestPeerBatchImportClock(t *testing.T) {
	b := testBridge(t)
	now := epoch.Add(125 * time.Millisecond)
	files := []Attachment{{Name: "x.txt", Data: []byte("sample")}}
	current := []byte(`{"items":[{"kind":"file","name":"x.txt"}],"started":1700000000,"last":1700000000.125,"until":1700000010.125}`)
	if !b.LoadBatchAt("主控", false, current, files, now) {
		t.Fatal("last equal to import time is valid")
	}
	future := []byte(`{"items":[{"kind":"file","name":"x.txt"}],"started":253402290000,"last":253402290000,"until":253402290010}`)
	if b.LoadBatchAt("主控", false, future, files, now) ||
		b.LoadBatchAt("主控", false, current, files, now.Add(-time.Nanosecond)) ||
		b.LoadBatchAt("主控", false, current, files, time.Time{}) {
		t.Fatal("accepted a future observation")
	}
	if got, ok := b.ExportBatch("主控", false); !ok || !bytes.Equal(got, current) {
		t.Fatal("failed import changed existing batch")
	}
	if !b.LoadBatchAt("主控", false, current, files, now.Add(time.Hour)) || !b.HasStagedBatch() {
		t.Fatal("overdue batch must wait for a normal flush")
	}
	if got := b.Flush(now.Add(time.Hour), false); len(got) != 1 || got[0].Body != "@data/transfer/in/x.txt" {
		t.Fatal(got)
	}
	if !b.LoadBatch("主控", false, future, files) || !b.LoadBatchAt("主控", false, []byte("{}"), nil, now) || b.HasStagedBatch() {
		t.Fatal("clock-free compatibility or explicit clear failed")
	}
}

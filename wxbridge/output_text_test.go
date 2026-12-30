package wxbridge

import (
	"strings"
	"testing"
	"time"
)

func TestOutputTextOffer(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		size                  int
		kind, display, reason string
	}{
		{"图.JPEG", 1023, "jpg", "1023 B", "manual"},
		{"a.Jpe", 1024, "jpg", "1 KB", "manual"},
		{"a.b.txT", 2047, "txt", "1 KB", "manual"},
		{"a.XLSX", 1048575, "xlsx", "1023 KB", "confirmation"},
		{"a.zip", 1048576, "zip", "1.0 MB", "confirmation"},
		{"a.pptx", 1572864, "pptx", "1.5 MB", "confirmation"},
		{"a.docx", 20 << 20, "docx", "20.0 MB", "confirmation"},
	} {
		extra := ""
		if tc.reason == "confirmation" {
			extra = "里面的内容看不到，"
		}
		want := "工作区里生成了文件「" + tc.name + "」（" + tc.kind + "，" + tc.display + "）。" + extra + "要的话发 /取 " + tc.name
		if got := OutputOffer(FileDecision{Status: "offered", Name: tc.name, Reason: tc.reason, Size: tc.size}); got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}
func TestOutputTextNoLeak(t *testing.T) {
	const raw = "../private/token.txt"
	for _, s := range []string{OutputOffer(FileDecision{Name: raw, Status: "offered"}), OutputHeld(FileDecision{Name: raw}), OutputFailure(raw, raw, false), OutputFailure("a.txt", raw, true), MentionListFailure(raw), OutputMiss(time.Time{}, raw, nil)} {
		if strings.Contains(s, "private") {
			t.Fatal(s)
		}
	}
	for _, f := range []FileDecision{{Name: "a.txt", Status: "failed"}, {Name: "a.txt", Status: "offered", Size: -1}} {
		if OutputOffer(f) != "" {
			t.Fatal(f)
		}
	}
}
func TestOutputTextSelectors(t *testing.T) {
	now := time.Unix(1700000000, 0)
	a := []OfferInfo{{Name: "图1.png", Modified: now.Add(-150 * time.Second), Size: 1111}, {Name: "图2.png", Modified: now, Size: 80}}
	for i := range 11 {
		a = append(a, OfferInfo{Name: string(rune('a'+i)) + ".txt", Modified: now, Size: i + 1})
	}
	if got := OutputMiss(now, "图", a); got != "「图」对上了好几个，写完整一点：\n1. 图2.png（80 B，0 分钟前）\n2. 图1.png（1 KB，2 分钟前）" {
		t.Fatal(got)
	}
	if got := OutputMiss(now, "没有", a); strings.Count(got, "\n") != 10 || strings.Contains(got, "图1.png") || !strings.Contains(got, "10. i.txt") {
		t.Fatal(got)
	}
	if got := OutputMiss(now, "没有", nil); got != "工作区 out/ 里没有「没有」，现在那里是空的" {
		t.Fatal(got)
	}
	if a[0].Name != "图1.png" {
		t.Fatal("changed caller's order")
	}
}
func TestOutputTextStage(t *testing.T) {
	now := time.Unix(1700000000, 0)
	o := NewOutbound(true)
	file := Attachment{Name: "材料.txt", Data: []byte("合成")}
	if d := o.CheckDirectory(now, "甲", "auto", file, true); d.Status != "failed" || d.Reason != "stage" || d.ID != "" || len(o.pending)+len(o.recent) != 0 {
		t.Fatal(d)
	}
	if d := o.Check(now, "甲", "auto", file); d.Reason != "duplicate" {
		t.Fatal(d)
	}
	d := o.CheckDirectory(now, "甲", "mention", file, false)
	if d.Status != "queued" || d.ID != "file-1" {
		t.Fatal(d)
	}
	if _, ok := o.Take(now, "甲", d.ID); !ok {
		t.Fatal(d)
	}
	if d := o.CheckDirectory(now.Add(599*time.Second), "甲", "mention", file, true); d.Reason != "duplicate" {
		t.Fatal(d)
	}
	if d := o.CheckDirectory(now.Add(600*time.Second), "甲", "mention", file, false); d.ID != "file-2" {
		t.Fatal(d)
	}
}

func TestOutputTextExtensions(t *testing.T) {
	names := []string{".txt", "secret.txt", "一.Txt", "二.txt"}
	if d := PlanGetBeforeExtensions("甲", ".txt", names); d.Status != "held" {
		t.Fatal(d)
	}
	if d := PlanGet("甲", ".tXt", names); d.Reason != "ambiguous" || len(d.Choices) != 2 {
		t.Fatal(d)
	}
	if d := PlanGet("甲", ".txt", []string{".txt", "一.txt"}); d.Name != "一.txt" || d.Status != "candidate" {
		t.Fatal(d)
	}
	for _, s := range []string{".", "..", ".env", ".txt/aa", ".txt.txt"} {
		if d := PlanGet("甲", s, names); d.Status != "held" {
			t.Fatal(d)
		}
	}
	if got := OutputFailure("", "not-configured", false); got != "没法取文件：文件通道没打开（管理页面里这个通讯区的「文件通道」开关）" {
		t.Fatal(got)
	}
}

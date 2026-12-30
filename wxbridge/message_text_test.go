package wxbridge

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

func TestCleanText(t *testing.T) {
	if got := NormalizeText("　甲　乙\r\u200b\n  丙\u001f"); got != "甲　乙\n\n  丙" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		value  string
		inline bool
		want   CleanedText
	}{
		{"[Contact Card]", true, CleanedText{Status: "unsupported"}},
		{"[ Contact Card]", false, CleanedText{Status: "ok", Text: "[ Contact Card]"}},
		{"[ \u001d语音 ]", false, CleanedText{Status: "unsupported"}},
		{"[文\n件]", false, CleanedText{Status: "ok", Text: "[文\n件]"}},
		{"[红包]", false, CleanedText{Status: "unsupported"}},
		{"[微笑] [OK] [Smile]arr[0]", false, CleanedText{Status: "ok", Text: "[OK] arr[0]"}},
		{"甲：早\n-\u001c-\u001c-\u001c-\n[Smile]", true, CleanedText{Status: "empty", Quoted: true}},
		{"甲：早\n- - - -\n乙：你好\n- - - -\n  正文\n    缩进", false, CleanedText{"ok", "正文\n    缩进", true}},
		{"「甲：原[微笑]话」\n-\u001c-\u001c-\u001c-\n新\u2003话", true, CleanedText{"ok", "上一条你说的：原话\n新 话", true}},
		{"- - - -\n[图片]", false, CleanedText{Status: "ok", Text: "[图片]"}},
	} {
		if got := CleanText(tc.value, tc.inline); got != tc.want {
			t.Fatalf("%q: got %#v want %#v", tc.value, got, tc.want)
		}
	}
}

func TestDecideText(t *testing.T) {
	for _, c := range []struct {
		ocr, copy, notification string
		retried                 bool
		want                    TextDecision
	}{
		{"错字", "好字", "", false, TextDecision{"use", "copy", "好字", true}},
		{"早", "长消息", "早", false, TextDecision{"retry", "copy", "", false}},
		{"早", "长消息", "早", true, TextDecision{"use", "notify", "早", true}},
		{"", "长消息", "", true, TextDecision{"use", "ocr", "", false}},
		{"", "好", "", false, TextDecision{"use", "copy", "好", true}},
		{"原话", "", "原话…", false, TextDecision{"use", "ocr", "原话", false}},
		{"Ａ B", "A　B[微笑]", "", false, TextDecision{"use", "copy", "A　B[微笑]", true}},
		{"12345678901234567890", "12345678901234567abc", "", false, TextDecision{"use", "copy", "12345678901234567abc", true}},
		{"12345678901234567890", "1234567890123456abcd", "", false, TextDecision{"retry", "copy", "", false}},
	} {
		if got := DecideText(c.ocr, c.copy, c.notification, c.retried); got != c.want {
			t.Fatalf("%+v: %#v", c, got)
		}
	}
}

func TestMessageIngressDistance(t *testing.T) {
	// Independent scalar edit distance for mixed Unicode and carry edges.
	distance := func(a, b []rune) int {
		row := make([]int, len(b)+1)
		for j := range row {
			row[j] = j
		}
		for i, x := range a {
			diag := row[0]
			row[0] = i + 1
			for j, y := range b {
				cost := 1
				if x == y {
					cost = 0
				}
				row[j+1], diag = min(row[j]+1, row[j+1]+1, diag+cost), row[j+1]
			}
		}
		return row[len(b)]
	}
	random := rand.New(rand.NewPCG(140, 11))
	draw := func(n int) []rune {
		chars := []rune("甲🙂中abcd123")
		s := make([]rune, n)
		for i := range s {
			s[i] = chars[random.IntN(len(chars))]
		}
		return s
	}
	for _, n := range []int{0, 1, 7, 63, 64, 65, 127, 128, 129, 191, 192, 513} {
		for range 24 {
			a, b := draw(n+random.IntN(70)), draw(n)
			d := distance(a, b)
			if !withinMessageDistance(a, b, d) || d > 0 && withinMessageDistance(a, b, d-1) {
				t.Fatal(n, len(a), d)
			}
			if longSourceMatch(a, b) != (d <= len(a)*15/100) {
				t.Fatal("wrong threshold", n, d)
			}
		}
	}
	text := strings.Repeat("汉字abcd", 1000)
	if !DecideText(text, "问"+text[:len(text)-1], "", false).Auto ||
		!DecideText(text, "", text+"字", false).Auto ||
		DecideText(text, strings.Repeat("替", 6000), "", false).Action != "retry" {
		t.Fatal("long evidence comparison")
	}
}

func TestMessageGateConfirmation(t *testing.T) {
	b := testBridge(t)
	e := direct("")
	e.Copied = "字"
	r := b.HandleSelected(epoch, e)
	if r.Reason != "pending" || r.Reply != "我识别到的是：\n字\n回 /确认 才发给 claude，10 分钟内有效" {
		t.Fatal(r)
	}
	if r = b.HandleSelected(epoch, direct("@codex 确认")); r.Agent != "codex" || r.Body != "确认" {
		t.Fatal(r)
	}
	if r = b.HandleSelected(epoch, direct("确认")); r.Agent != "claude" || r.Body != "字" {
		t.Fatal(r)
	}
	if r = b.HandleSelected(epoch, direct("/确认")); r.Reply != noConfirmation {
		t.Fatal(r)
	}
	if r = b.HandleSelected(epoch, direct("/FİLES")); r.Command != "" || !strings.HasPrefix(r.Reply, "没有这个命令：/FİLES。") {
		t.Fatal(r)
	}
	if r = b.HandleSelected(epoch, direct("/新 CODEX")); r.Reply != "当前目标：codex" {
		t.Fatal(r)
	}
	if r = b.HandleSelected(epoch, direct("/新 其他")); r.Reply != "没有这个目标。目标：claude、codex；当前是 codex" {
		t.Fatal(r)
	}
	if r = b.HandleSelected(epoch, direct("请处理")); r.Agent != "codex" {
		t.Fatal(r)
	}
}

func TestMessageGateNoticesAndGroups(t *testing.T) {
	b := testBridge(t)
	e := direct("")
	if r := b.HandleSelected(epoch, e); r.Action != "reply" || r.Reason != "no-text" {
		t.Fatal(r)
	}
	e.Title = "Me"
	if r := b.HandleSelected(epoch.Add(59*time.Second), e); r.Action != "drop" {
		t.Fatal(r)
	}
	if r := b.HandleSelected(epoch.Add(time.Minute), e); r.Action != "reply" {
		t.Fatal(r)
	}
	if r := b.HandleSelected(epoch, room("旧：@助手 早\n- - - -\n新内容")); r.Reason != "no-at" {
		t.Fatal(r)
	}
	g := room("")
	g.OCR = "＠\u001c助手\u2005原话"
	g.Notified = g.OCR
	r := b.HandleSelected(epoch, g)
	if r.Reason != "pending" || r.ReplyTo != "主控" || !strings.Contains(r.Reply, "\n原话\n") {
		t.Fatal(r)
	}
	if r = b.HandleSelected(epoch, direct("/确认")); r.Body != "张三：原话" || r.Peer != "项目组" || r.ReplyTo != "主控" {
		t.Fatal(r)
	}
	if r = b.HandleSelected(epoch, room("@助手 /停")); r.Reply != "张三：群里不能用命令" {
		t.Fatal(r)
	}
}

func TestMessageIngressRetry(t *testing.T) {
	b := testBridge(t)
	text := "核对长记录"
	e := direct("")
	e.OCR, e.Copied, e.ID = text, "其他气泡", "first"
	next := direct("后续任务")
	next.ID = "second"
	b.ObserveSelected(epoch, "主控", []Event{direct("首页")}, false)
	frame := []Event{direct("首页"), e, next}
	_, out := b.ObserveSelected(epoch, "主控", frame, false)
	if len(out) != 1 || out[0].Action != "retry" {
		t.Fatal(out)
	}
	frame[1].Retried, frame[1].Copied = true, text
	_, out = b.ObserveSelected(epoch, "主控", frame, false)
	if len(out) != 2 || out[0].Body != text || out[1].Body != "后续任务" {
		t.Fatal(out)
	}
	if _, again := b.ObserveSelected(epoch, "主控", frame, false); len(again) != 0 {
		t.Fatal(again)
	}
	empty := ""
	e.ID, e.Notified, e.RetryCopy = "notify", text, &empty
	if r := b.HandleSelected(epoch, e); r.Action != "forward" || r.Body != text {
		t.Fatal(r)
	}
	e.ID, e.Copied, e.RetryCopy = "first-copy", text, &next.Text
	if r := b.HandleSelected(epoch, e); r.Body != text {
		t.Fatal(r)
	}
	e.ID, e.Retried = "invalid", true
	if r := b.HandleSelected(epoch, e); r.Reason != "invalid-event" {
		t.Fatal(r)
	}
	tooMuch := strings.Repeat("t", 128<<10)
	e.Retried, e.RetryCopy = false, &tooMuch
	if e.ValidTextEvidence() {
		t.Fatal("oversized retry")
	}
	legacy := testBridge(t)
	legacy.SetLegacyMessages(true)
	legacy.ObserveSelected(epoch, "主控", frame[:1], false)
	frame[1].Retried, frame[1].Copied = false, "其他气泡"
	if _, old := legacy.ObserveSelected(epoch, "主控", frame, false); len(old) != 2 || old[0].Action != "retry" || old[1].Body != "后续任务" {
		t.Fatal(old)
	}
	if _, old := legacy.ObserveSelected(epoch, "主控", frame, false); len(old) != 0 {
		t.Fatal(old)
	}
}

func TestMessageGateLostFrame(t *testing.T) {
	b := testBridge(t)
	b.ObserveSelected(epoch, "项目组（3）", []Event{room("旧内容")}, true)
	e := room("")
	e.OCR, e.Copied = "@助手 请核对", "另一条消息"
	frame := []Event{e}
	how, items := b.ObserveSelected(epoch, "项目组（3）", frame, true)
	if how != "lost" || len(items) != 1 || items[0].Reason != "pending" || items[0].ReplyTo != "主控" {
		t.Fatal(how, items)
	}
	if _, items = b.ObserveSelected(epoch, "项目组（3）", frame, true); len(items) != 0 {
		t.Fatal(items)
	}
	if got := b.HandleSelected(epoch, direct("/确认")); got.Body != "张三：请核对" {
		t.Fatal(got)
	}
}

func TestMessageIngressExpandedShift(t *testing.T) {
	long := strings.Repeat("\ufdfa", 6400)
	if !DecideText("x"+long, long+"y", "", false).Auto {
		t.Fatal("low distance after compatibility expansion")
	}
}

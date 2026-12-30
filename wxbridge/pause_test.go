package wxbridge

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
)

func TestPauseCommand(t *testing.T) {
	b, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	auto := "现在是：运行中。微信桥接着工作。\n要暂停：再点一次这个图标，或执行  wxbridge pause on"
	manual := "现在是：已暂停（人工模式）。微信桥只看不动。\n要恢复：再点一次这个图标，或执行  wxbridge pause off"
	usage := "用法：wxbridge pause [on|off|status]（不带参数是切换）"
	for i, tc := range []struct {
		args []string
		want PauseResult
	}{
		{[]string{"status"}, PauseResult{0, auto, "auto", false}},
		{nil, PauseResult{0, manual, "manual", true}},
		{[]string{"--here", "on"}, PauseResult{0, manual, "manual", false}},
		{[]string{"status", "--here"}, PauseResult{0, manual, "manual", false}},
		{[]string{"on", "--here", "off"}, PauseResult{2, usage, "manual", false}},
		{[]string{"On"}, PauseResult{2, usage, "manual", false}},
		{[]string{""}, PauseResult{2, usage, "manual", false}},
		{[]string{"--here", "off", "--here"}, PauseResult{0, auto, "auto", true}},
		{[]string{"off"}, PauseResult{0, auto, "auto", false}},
		{[]string{"on", "--here"}, PauseResult{0, manual, "manual", true}},
		{[]string{"toggle"}, PauseResult{0, auto, "auto", true}},
	} {
		got := b.PauseCommand(tc.args, "")
		if got != tc.want || b.Mode() != tc.want.Mode || !b.PendingMode(0) {
			t.Fatalf("step %d got %+v", i, got)
		}
	}
	body, err := json.Marshal(b.PauseCommand([]string{"status"}, ""))
	if err != nil || !strings.HasPrefix(string(body), `{"code":0,"text":"`) ||
		!strings.HasSuffix(string(body), `"mode":"auto","changed":false}`) {
		t.Fatal("status must include zero code and unchanged flag")
	}
}

func TestPauseCommandDesktop(t *testing.T) {
	b, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	fromAuto := pauseAuto + "\n\n要切到人工（微信桥只看不动，不收不发）吗？输入 y 再回车就切；直接关掉这个窗口就是不改：\n"
	fromManual := pauseManual + "\n\n要切到自动（微信桥接着自动收发）吗？输入 y 再回车就切；直接关掉这个窗口就是不改：\n"
	for _, answer := range []string{"", "\n", "yes please", "y\nno", "是的", "好吧", "Ｙ", "yeſ", "y!"} {
		want := PauseResult{0, fromAuto + "没有改。微信桥照常自动工作。这个窗口可以关掉了", "auto", false}
		if got := b.PauseCommand([]string{"--here"}, answer); got != want || b.Mode() != "auto" {
			t.Fatalf("unconfirmed toggle %+v", got)
		}
	}
	for _, answer := range []string{"y", " Y ", "yes", "\u3000YeS\x1e", "是", "好"} {
		want := PauseResult{0, fromAuto + pauseManual, "manual", true}
		if got := b.PauseCommand([]string{"--here", "toggle", "--here"}, answer); got != want || b.Mode() != "manual" {
			t.Fatalf("confirmed pause %+v", got)
		}
		want = PauseResult{0, fromManual + "没有改。还是人工模式。这个窗口可以关掉了", "manual", false}
		if got := b.PauseCommand([]string{"--here"}, ""); got != want || b.Mode() != "manual" {
			t.Fatalf("empty input %+v", got)
		}
		want = PauseResult{0, fromManual + pauseAuto, "auto", true}
		if got := b.PauseCommand([]string{"toggle", "--here"}, answer); got != want || b.Mode() != "auto" {
			t.Fatalf("confirmed resume %+v", got)
		}
	}
}

func TestPauseCommandSequence(t *testing.T) {
	b, err := New(Config{InlineQuotes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !b.PendingMode(0) || !b.PendingMode(0) || !b.SetMode("manual", 0) || b.PendingMode(0) ||
		!b.PendingMode(4) || !b.SetMode("manual", 4) {
		t.Fatal("sequence zero and newer requests")
	}
	b.PauseCommand([]string{"off"}, "")
	saved := b.SavedMode()
	if saved != (SavedMode{Sequence: 4, HaveSequence: true, Inline: true}) {
		t.Fatalf("desktop rewrote request state %+v", saved)
	}
	restored, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	restored.RestoreMode(saved)
	if restored.PendingMode(3) || restored.PendingMode(4) || restored.SetMode("manual", 4) ||
		restored.Mode() != "auto" || !restored.PendingMode(5) || !restored.SetMode("manual", 5) {
		t.Fatal("a restart must preserve the local decision until a newer request")
	}
}

func TestPauseCommandConcurrent(t *testing.T) {
	b, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() {
			if !b.PauseCommand(nil, "").Changed || !b.PendingMode(0) {
				t.Error("non-atomic toggle")
			}
		})
	}
	group.Wait()
	if b.Mode() != "auto" {
		t.Fatal("lost a concurrent toggle")
	}
}

func TestPauseCommandApplyModeRequest(t *testing.T) {
	b, err := New(Config{InlineQuotes: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, test := range []struct {
		mode          string
		seq           uint64
		fault, result string
		saved         SavedMode
	}{
		{"Manual", 0, "", "invalid", SavedMode{Inline: true}},
		{"manual", 0, "bad", "invalid", SavedMode{Inline: true}},
		{"manual", 0, "pause-error", "pause-error", SavedMode{Inline: true}},
		{"manual", 0, "sequence-error", "sequence-error", SavedMode{Inline: true, Manual: true}},
		{"manual", 0, "", "applied", SavedMode{Inline: true, Manual: true, HaveSequence: true}},
		{"auto", 0, "pause-error", "stale", SavedMode{Inline: true, Manual: true, HaveSequence: true}},
		{"auto", 1, "pause-error", "pause-error", SavedMode{Inline: true, Manual: true, HaveSequence: true}},
		{"auto", 1, "sequence-error", "sequence-error", SavedMode{Inline: true, HaveSequence: true}},
		{"auto", 1, "", "applied", SavedMode{Inline: true, HaveSequence: true, Sequence: 1}},
		{"manual", 0, "", "stale", SavedMode{Inline: true, HaveSequence: true, Sequence: 1}},
		{"manual", 1, "sequence-error", "stale", SavedMode{Inline: true, HaveSequence: true, Sequence: 1}},
		{"manual", 1, "unknown", "invalid", SavedMode{Inline: true, HaveSequence: true, Sequence: 1}},
	} {
		got := b.ApplyModeRequest(test.mode, test.seq, test.fault)
		if got != test.result || b.SavedMode() != test.saved {
			t.Fatalf("step %d: %s %+v", i, got, b.SavedMode())
		}
	}
}

func TestPauseCommandRetrySequenceAfterRestart(t *testing.T) {
	b, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	if b.ApplyModeRequest("manual", 5, "") != "applied" || b.ApplyModeRequest("auto", 6, "sequence-error") != "sequence-error" || b.Mode() != "auto" {
		t.Fatal("expected only the pause flag to change on the second poll")
	}
	restored, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	restored.RestoreMode(b.SavedMode())
	restored.PauseCommand([]string{"on"}, "")
	if !restored.PendingMode(6) || restored.ApplyModeRequest("auto", 6, "") != "applied" || restored.Mode() != "auto" {
		t.Fatal("unrecorded control should retry after restart")
	}
	restored.PauseCommand([]string{"on"}, "")
	if restored.PendingMode(6) || restored.ApplyModeRequest("auto", 6, "") != "stale" || restored.Mode() != "manual" {
		t.Fatal("completed control must leave later desktop choices intact")
	}
}

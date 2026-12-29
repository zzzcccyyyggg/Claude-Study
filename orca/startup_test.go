package orca

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const loadingScreen = `{"terminal":{"tail":["loading"]}}`
const startupScreen = `{"terminal":{"tail":["Update available","esc skip"]}}`

func TestStartupScreen(t *testing.T) {
	for _, tc := range []struct {
		lines []string
		want  string
	}{
		{[]string{"Do you trust this folder?", "│ 1. Yes │"}, "trust"},
		{[]string{"Do you trust this folder?", "no"}, ""},
		{[]string{"Bypass Permissions mode", "Yes, I accept"}, "warning"},
		{[]string{"Bypass Permissions mode", "you accept all responsibility"}, ""},
		{[]string{"Update available"}, ""},
		{[]string{"Update available", "esc skip"}, "update"},
		{[]string{"Enter to confirm", "Yes"}, ""},
		{append([]string{"Update available", "esc skip"}, strings.Fields(strings.Repeat(" x", 14))...), ""},
	} {
		if got := StartupPrompt(tc.lines); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}

func TestStartupWindow(t *testing.T) {
	for _, created := range []bool{false, true} {
		h := newHarness(t)
		h.run(Frame{Kind: "open"}, "list")
		if created {
			h.ok("list", `{}`, "create")
			h.ok("create", `{"handle":"term_a"}`, "before")
		} else {
			h.ok("list", `{"terminals":[{"title":"ext-codex","handle":"term_a"},{"title":"ext-codex","handle":"term_a"}]}`, "before")
		}
		h.now = h.now.Add(89 * time.Second)
		for i := range 45 {
			if got := h.ok("before", loadingScreen, "before"); got.Delay != 2 {
				t.Fatal(i, got)
			}
			h.now = h.now.Add(1999 * time.Millisecond)
			h.ok("before", agentBefore, "refuse")
			h.now = h.now.Add(time.Millisecond)
		}
		if got := h.ok("before", loadingScreen, "open"); got.Reason != "starting" || got.Delay != 10 {
			t.Fatal(got)
		}
		h.now = h.now.Add(10 * time.Second)
		h.run(Frame{Kind: "open"}, "list")
		h.ok("list", agentList, "before")
		if got := h.ok("before", startupScreen, "before"); got.Delay != 2 {
			t.Fatal(got)
		}
		for range 3 {
			h.now = h.now.Add(2 * time.Second)
			h.ok("before", startupScreen, "before")
		}
		h.now = h.now.Add(2 * time.Second)
		if got := h.ok("before", startupScreen, "open"); got.Delay != 30 || got.Reason != "blocked" {
			t.Fatal(got)
		}
	}
}

func TestStartupAttachCachedAndRetry(t *testing.T) {
	h := newHarness(t)
	h.run(Frame{Kind: "open", Mode: "attach"}, "list")
	h.ok("list", agentList, "before")
	if got := h.ok("before", startupScreen, "open"); got.Reason != "blocked" {
		t.Fatal(got)
	}
	h.now = h.now.Add(10 * time.Second)
	if v := h.run(Frame{Kind: "open"}, "before"); v.Handle != "term_a" {
		t.Fatal(v)
	}
	h.ok("before", `{"terminal":{"handle":"term_other","status":"exited"}}`, "refuse")
	h.ok("before", `{"terminal":{"handle":"term_other","source":"log"}}`, "refuse")
	gone := Frame{Kind: "before", Handle: "term_a", Envelope: json.RawMessage(`{"ok":false,"error":{"code":"terminal_not_found"}}`)}
	h.run(gone, "list")
	h.ok("list", agentList, "before")
	if got := h.run(gone, "failed"); got.Reason != "no-terminal" {
		t.Fatal(got)
	}

	h = newHarness(t)
	h.run(Frame{Kind: "open", Mode: "attach"}, "list")
	h.ok("list", agentList, "before")
	h.ok("before", agentBefore, "idle")
	h.ok("idle", agentIdle, "send")
	h.ok("send", `{"send":{"accepted":true,"prompt":{"requestId":"receipt"}}}`, "open")
	h.now = h.now.Add(10 * time.Second)
	h.run(Frame{Kind: "open", Retry: "receipt"}, "before")
	if v := h.run(gone, "failed"); v.Reason != "no-terminal" {
		t.Fatal(v)
	}
}

func TestStartupV5AndIdleTiming(t *testing.T) {
	for _, legacy := range []bool{true, false} {
		h := newHarness(t)
		step := h.b.Step
		if legacy {
			step = h.b.StepV5
		}
		feed := func(k, body string) Transition {
			need, e := h.b.Next(h.q, h.id, &h.turn, h.now)
			if e != nil || need.Next != k {
				t.Fatal(need, e)
			}
			f := Frame{Kind: k, Handle: need.Handle}
			if body != "" {
				f.Envelope = json.RawMessage(`{"ok":true,"result":` + body + `}`)
			}
			v, e := step(h.q, h.now, h.id, &h.turn, f)
			if e != nil {
				t.Fatal(e)
			}
			return v
		}
		feed("open", "")
		feed("list", agentList)
		out := feed("before", loadingScreen)
		if legacy && (out.Next != "failed" || out.Reason != "not-agent") || !legacy && out.Delay != 2 {
			t.Fatal(out)
		}
		h = newHarness(t)
		if legacy {
			step = h.b.StepV5
		} else {
			step = h.b.Step
		}
		h.prepare()
		feed("send", agentSent)
		h.now = h.now.Add(29 * time.Second)
		feed("wait", agentIdle)
		h.now = h.now.Add(2 * time.Second)
		out = feed("after", agentBefore)
		if legacy && out.Next != "completed" || !legacy && out.Delay != 3 {
			t.Fatal(out)
		}
	}
}

func TestStartupSplitPreservesHardCut(t *testing.T) {
	n := ReplyLimit - len("[codex 3/3] ")
	s := strings.Repeat("字", n) + "\n下一行补足长度"
	got, _ := Split(s, "codex", "")
	old, _ := SplitV5(s, "codex", "")
	if len(got) != 2 || len(old) != 2 || got[1] != "[codex 2/2] \n下一行补足长度" || old[1] != "[codex 2/2] 下一行补足长度" {
		t.Fatal(got, old)
	}
}

func TestStartupFixtureRejectsConflictingObservations(t *testing.T) {
	for _, q := range []AssistantInput{{Startup: "other"}, {Wait: "other"}, {Wait: "timeout", Startup: "prompt"}, {Startup: "loading", Answer: "answer"}, {Wait: "empty", Busy: true}, {Wait: "exited", Blocked: "abc"}} {
		if q.Validate() != ErrInvalid {
			t.Fatal(q)
		}
	}
}

package orca

import "testing"

func TestFixtureTerminalReadOnly(t *testing.T) {
	x := newFixtureLoop()
	probe := func(work, sender, agent, state string, live bool) {
		t.Helper()
		v := x.source.Terminal(&x.backend, x.queue, work, sender, agent)
		if v.State != state || v.Live != live {
			t.Fatalf("want %s %t, got %+v", state, live, v)
		}
	}
	probe("区甲", "相同标题", "codex", "down", false)
	if x.queue.data.Sequence != 0 || len(x.source.panes) != 0 || len(x.backend.bindings) != 0 {
		t.Fatal("lookup created a terminal")
	}
	r := x.submit(t, "区甲", "codex", "问题")
	var turn Turn
	h := x.start(t, r, &turn, true)
	x.source.ObserveTerminal(&x.backend, &turn, "send", Transition{Next: "wait", Handle: h})
	probe("区甲", r.Sender, "codex", "busy", true)
	probe("区乙", r.Sender, "codex", "down", false)
	probe("区甲", r.Sender, "claude", "down", false)
	probe("区甲", "其他标题", "codex", "down", false)
	next := x.steps(t, r, &turn, AssistantInput{Answer: "答复"}, "wait", "after")
	x.source.ObserveTerminal(&x.backend, &turn, "after", next)
	probe("区甲", r.Sender, "codex", "idle", true)
	x.backend.Relaunch(r.Session, false)
	probe("区甲", r.Sender, "codex", "down", false)
	x.source.ObserveTerminal(&x.backend, &turn, "after", next)
	probe("区甲", r.Sender, "codex", "down", false)
	x.source.Relaunch(r.Session, false)
	if len(x.source.views) != 0 || len(x.source.panes[r.Session].remaining) != 1 {
		t.Fatal("stale observation retained")
	}
}

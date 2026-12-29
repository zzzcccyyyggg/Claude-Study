package orca

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

func (h *backendHarness) preview(want Transition) {
	h.t.Helper()
	before, err := h.q.Snapshot()
	if err != nil {
		h.t.Fatal(err)
	}
	for range 3 {
		got, err := h.b.Next(h.q, h.id, &h.turn, h.now)
		if err != nil || got != want {
			h.t.Fatalf("Next: %+v, %v, want %+v", got, err, want)
		}
	}
	after, err := h.q.Snapshot()
	if err != nil || !bytes.Equal(before, after) {
		h.t.Fatal("preview changed queue", err)
	}
}

func (h *backendHarness) nextMessage() {
	h.t.Helper()
	if _, pending := h.q.Progress(h.id); pending {
		if err := h.q.Complete(h.id, "done"); err != nil {
			h.t.Fatal(err)
		}
	}
	r, err := h.q.Submit("work", "ext-codex", "codex", "补充")
	if err != nil || r.Session != h.turn.receipt.Session {
		h.t.Fatal(r, err)
	}
	h.id, h.turn = r.ID, Turn{}
	h.run(Frame{Kind: "open"}, "list")
}

func TestRelaunchNewHandleAndReuse(t *testing.T) {
	for _, tc := range []struct {
		closed bool
		result string
	}{{true, "ok"}, {false, "close-failed"}} {
		t.Run(tc.result, func(t *testing.T) {
			h := newHarness(t)
			h.run(Frame{Kind: "open"}, "list")
			h.ok("list", "{}", "create")
			h.ok("create", `{"handle":"term_a"}`, "before")
			s := h.turn.receipt.Session
			if err := h.q.Complete(h.id, "done"); err != nil {
				t.Fatal(err)
			}
			if got := h.b.Relaunch(s, tc.closed); got != tc.result {
				t.Fatal(got)
			}
			h.nextMessage()
			// The creation cooldown is gone, even with multiple live matches.
			h.ok("list", `{"terminals":[{"handle":"term_a","title":"ext-codex"},{"handle":"term_b","title":"ext-codex"}]}`, "create")
			h.ok("create", `{"handle":"term_a"}`, "refuse")
			h.ok("create", `{"handle":"term_b"}`, "refuse")
			h.preview(Transition{Next: "create"})
			if got := h.ok("create", `{"handle":"term_c"}`, "before"); got.Handle != "term_c" {
				t.Fatal(got)
			}
			h.nextMessage()
			got := h.ok("list", `{"terminals":[{"handle":"term_a","title":"ext-codex"},{"handle":"term_c","title":"renamed"}]}`, "before")
			if got.Handle != "term_c" {
				t.Fatal(got)
			}
			h.run(Frame{Kind: "before", Handle: "term_a", Envelope: json.RawMessage(`{"ok":true}`)}, "refuse")
			h.nextMessage()
			// A disconnected replacement cannot cause fallback to the old model.
			if v := h.ok("list", agentList, "failed"); v.Reason != "launch-failed" {
				t.Fatal(v)
			}
			h.b.Relaunch(s, true)
			h.nextMessage()
			h.ok("list", "{}", "create")
			h.ok("create", `{"handle":"term_c"}`, "refuse")
			h.ok("create", `{"handle":"term_a"}`, "refuse")
			h.ok("create", "{}", "relist")
			got = h.ok("relist", `{"terminals":[{"handle":"term_a","title":"ext-codex"},{"handle":"term_d","title":"ext-codex"}]}`, "before")
			if got.Handle != "term_d" {
				t.Fatal(got)
			}
		})
	}
}

func TestRelaunchFailuresAndAttach(t *testing.T) {
	h := newHarness(t)
	s := h.q.Pending()[0].Session
	if h.b.Relaunch(s, false) != "ok" {
		t.Fatal("absent handle requires no close")
	}
	h.run(Frame{Kind: "open"}, "list")
	h.ok("list", agentList, "create")
	h.run(Frame{Kind: "create", Envelope: json.RawMessage(`{"ok":false,"error":{"code":"bad_request"}}`)}, "failed")
	h.nextMessage()
	h.ok("list", agentList, "failed")
	h.now = h.now.Add(600 * time.Second)
	h.nextMessage()
	h.ok("list", agentList, "create")
	h.ok("create", "{}", "relist")
	h.ok("relist", agentList, "failed")
	if h.b.Relaunch(s, false) != "ok" {
		t.Fatal("no replacement was bound")
	}
	h.nextMessage()
	h.ok("list", `{"terminals":[{"handle":"term_y","title":"ext-codex","connected":false}]}`, "create")
	h.ok("create", "{}", "relist")
	h.ok("relist", `{"terminals":[{"handle":"term_y","title":"ext-codex"}]}`, "failed")

	h = newHarness(t)
	for range 2 {
		h.run(Frame{Kind: "open", Mode: "attach"}, "list")
		h.ok("list", `{"terminals":[{"handle":"term_a","title":"DEV EXT-CODEX"}]}`, "before")
		s = h.turn.receipt.Session
		if err := h.q.Complete(h.id, "done"); err != nil {
			t.Fatal(err)
		}
		if h.b.Relaunch(s, false) != "ok" {
			t.Fatal("attach requires no close")
		}
		r, err := h.q.Submit("work", "ext-codex", "codex", "again")
		if err != nil {
			t.Fatal(err)
		}
		h.id, h.turn = r.ID, Turn{}
	}
	h.run(Frame{Kind: "open", Mode: "attach"}, "list")
	h.ok("list", "{}", "failed")
}

func TestNextReadOnlyAndStale(t *testing.T) {
	h := newHarness(t)
	r, err := h.q.Submit("work", "ext-codex", "codex", "排队")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{r.ID, "missing"} {
		if _, err := h.b.Next(h.q, id, &Turn{}, h.now); err != ErrNotReady {
			t.Fatal(id, err)
		}
	}
	if _, err := h.b.Next(h.q, h.id, nil, h.now); err != ErrNotReady {
		t.Fatal(err)
	}
	h.preview(Transition{Next: "open"})
	if h.turn.phase != "" || h.b.bindings != nil {
		t.Fatal("preview allocated a binding")
	}
	h.run(Frame{Kind: "open"}, "list")
	h.preview(Transition{Next: "list"})
	if _, err := h.b.Next(h.q, h.id, &Turn{}, h.now); err != ErrNotReady {
		t.Fatal("duplicate open", err)
	}
	h.ok("list", "{}", "create")
	h.preview(Transition{Next: "create"})
	h.ok("create", "{}", "relist")
	h.preview(Transition{Next: "relist"})
	h.ok("relist", agentList, "before")
	h.ok("before", `{"terminal":{"tail":["loading"]}}`, "before")
	for _, x := range []struct {
		elapsed time.Duration
		delay   int
	}{{0, 2}, {time.Second - time.Nanosecond, 2}, {time.Nanosecond, 1}, {time.Second, 0}} {
		h.now = h.now.Add(x.elapsed)
		h.preview(Transition{Next: "before", Handle: "term_a", Delay: x.delay})
	}
	h.ok("before", agentBefore, "idle")
	h.preview(Transition{Next: "idle", Handle: "term_a"})
	h.ok("idle", agentIdle, "send")
	h.preview(Transition{Next: "send", Handle: "term_a"})
	if err := h.q.SetAvailable("work", false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.b.Next(h.q, h.id, &h.turn, h.now); err != ErrNotReady {
		t.Fatal(err)
	}
	if err := h.q.SetAvailable("work", true); err != nil {
		t.Fatal(err)
	}
	h.b.Relaunch(h.turn.receipt.Session, true)
	if _, err := h.b.Next(h.q, h.id, &h.turn, h.now); err != ErrConflict {
		t.Fatal(err)
	}
	h.ok("send", agentSent, "refuse")
}

func TestNextRetryAndCollection(t *testing.T) {
	h := newHarness(t)
	h.prepare()
	h.ok("send", `{"send":{"accepted":true,"prompt":{"requestId":"retry","observation":"permission"}}}`, "open")
	h.now = h.now.Add(2100 * time.Millisecond)
	h.preview(Transition{Next: "open", Delay: 8, Retry: "retry"})
	h.now = h.now.Add(7900 * time.Millisecond)
	h.run(Frame{Kind: "open", Retry: "retry"}, "list")
	h.preview(Transition{Next: "list"})
	h.ok("list", agentList, "before")
	h.preview(Transition{Next: "before", Handle: "term_a"})
	h.ok("before", agentBefore, "send")
	h.preview(Transition{Next: "send", Handle: "term_a", Retry: "retry"})
	h.run(Frame{Kind: "send", Handle: "term_a", Retry: "retry", Envelope: json.RawMessage(`{"ok":true,"result":{"send":{"accepted":true,"prompt":{"requestId":"retry","stages":["turn_started"]}}}}`)}, "wait")
	h.preview(Transition{Next: "wait", Handle: "term_a"})
	lost := Frame{Kind: "wait", Handle: "term_a", Envelope: json.RawMessage(`{"ok":false,"error":{"code":"runtime_timeout"}}`)}
	h.run(lost, "probe")
	h.preview(Transition{Next: "probe", Handle: "term_a"})
	lost.Kind = "probe"
	h.run(lost, "wait")
	h.preview(Transition{Next: "wait", Handle: "term_a", Delay: 10})
	h.now = h.now.Add(10 * time.Second)
	h.ok("wait", agentIdle, "after")
	h.preview(Transition{Next: "after", Handle: "term_a"})
	h.ok("after", agentBefore, "wait")
	h.preview(Transition{Next: "wait", Handle: "term_a", Delay: 3})
	h.now = h.now.Add(3 * time.Second)
	h.ok("wait", agentIdle, "after")
	h.ok("after", `{"terminal":{"tail":["› 进度","• 已完成。","─ Worked for 3s","› Ask Codex to do anything","90% context left"]}}`, "completed")
	if _, err := h.b.Next(h.q, h.id, &h.turn, h.now); err != ErrNotReady {
		t.Fatal(err)
	}
}

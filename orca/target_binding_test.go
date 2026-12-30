package orca

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

func targetBackend(t *testing.T, raw string) Backend {
	t.Helper()
	cfg, err := ParseTargetConfig([]byte(raw), []string{"ws01"}, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewIsolatedBackendForTargets(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTargetBindingBeforeClaim(t *testing.T) {
	if _, err := NewIsolatedBackendForTargets(TargetConfig{}); err != ErrInvalid {
		t.Fatal("empty configuration")
	}
	now := time.Unix(500, 0)
	b := targetBackend(t, `{"targets":{"claude":{"environment":"ws01"}}}`)
	q := NewWithClock(func() time.Time { return now })
	for _, tc := range []struct{ ws, agent, thread, reason string }{
		{"ws01", "claude", "ext-claude", "no-worktree"},
		{"ws01", "codex", "ext-codex", "no-target"},
		{"ws01", "codex", "ext-claude-2", "no-target"},
		{"ws02", "claude", "ext-claude-g1", ErrConflict.Error()},
	} {
		p, err := q.SubmitOnce(tc.thread, tc.ws, tc.thread, tc.agent, "合成输入")
		if err != nil {
			t.Fatal(err)
		}
		var turn Turn
		if _, err := b.Next(q, p.ID, &turn, now); err == nil || err.Error() != tc.reason {
			t.Fatalf("preview %s: %v", tc.thread, err)
		}
		for _, kind := range []string{"open", "list", "create", "send"} {
			if _, err := b.Step(q, now, p.ID, &turn, Frame{Kind: kind}); err == nil || err.Error() != tc.reason {
				t.Fatalf("%s %s: %v", tc.thread, kind, err)
			}
		}
		if progress, ok := q.Progress(p.ID); !ok || progress.Phase != "queued" || turn.binding != nil || len(b.bindings) > 0 {
			t.Fatal("unavailable target claimed a queue entry or terminal")
		}
	}
	// A missing primary setting does not disable an independent slot.
	p, err := q.SubmitOnce("extra", "ws01", "ext-codex-2", "codex", "合成输入")
	if err != nil {
		t.Fatal(err)
	}
	var turn Turn
	if next, err := b.Step(q, now, p.ID, &turn, Frame{Kind: "open"}); err != nil || next.Next != "list" {
		t.Fatal(next, err)
	}
}

func TestTargetBindingIndependentSessions(t *testing.T) {
	b := targetBackend(t, `{"worktree":"path:/fallback","targets":{"codex":{"environment":"ws01","worktree":"branch:demo"},"claude":{"environment":"ws01","worktree":"path:/one"}}}`)
	now := time.Unix(900, 0)
	q := NewWithClock(func() time.Time { return now })
	var fixture Fixture
	for _, tc := range []struct{ agent, thread, observed string }{
		{"codex", "ext-codex", "/named checkout"},
		{"claude", "ext-claude", "/one"},
		{"codex", "ext-codex-2", "/fallback"},
		{"claude", "ext-claude-g1", "/fallback"},
	} {
		p, err := q.SubmitOnce(tc.thread, "ws01", tc.thread, tc.agent, "合成输入")
		if err != nil {
			t.Fatal(err)
		}
		var turn Turn
		for _, op := range []string{"open", "list", "create", "before", "idle", "send", "wait", "after"} {
			n, err := b.Next(q, p.ID, &turn, now)
			if err != nil || n.Next != op {
				t.Fatal(tc.thread, n, err)
			}
			frame, err := fixture.Frame(now, p, n, AssistantInput{Answer: "合成答复"})
			if err != nil {
				t.Fatal(err)
			}
			next, err := b.Step(q, now, p.ID, &turn, frame)
			if err != nil || op == "after" && next.Next != "completed" {
				t.Fatal(tc.thread, next, err)
			}
		}
		if b.OwnedHandle(p.Session) == "" ||
			b.MatchesTarget(p.Session, "ws01", tc.agent, tc.thread+"-2", "/other") ||
			b.MatchesTarget(p.Session, "ws01", "other", tc.thread, "/other") ||
			b.MatchesTarget(p.Session, "ws02", tc.agent, tc.thread, "/other") ||
			!b.MatchesTarget(p.Session, "ws01", tc.agent, tc.thread, tc.observed) ||
			b.MatchesWorktree(p.Session, "ws01", "") || b.MatchesWorktree(p.Session, "ws01", "/other") {
			t.Fatal("owner, title, or worktree check failed", tc.thread)
		}
	}
	data, err := q.Snapshot()
	if err != nil || bytes.Contains(data, []byte("/fallback")) || bytes.Contains(data, []byte("branch:demo")) || bytes.Contains(data, []byte("/named checkout")) {
		t.Fatal("configuration persisted into the queue", err)
	}
}

func TestTargetBindingRetryAndDrift(t *testing.T) {
	for _, tc := range []struct {
		config, title, path string
		reuse               bool
	}{
		{`{}`, "ext-codex", "", true},
		{`{"worktree":"path:/home/ws01"}`, "ext-codex", "", false},
		{`{"worktree":"path:/fallback","targets":{"codex":{"environment":"ws01","worktree":"path:/demo"}}}`, "ext-codex", "/demo", true},
		{`{"worktree":"path:/fallback","targets":{"codex":{"environment":"ws01","worktree":"path:/demo"}}}`, "ext-codex", "/fallback", false},
		{`{"worktree":"name:自定义"}`, "ext-codex", "/changed", false},
		{`{"worktree":"branch:demo"}`, "ext-codex-2", "/demo", false},
	} {
		h := &backendHarness{t: t, now: time.Unix(500, 0), b: targetBackend(t, tc.config)}
		h.q = NewWithClock(func() time.Time { return h.now })
		p, err := h.q.SubmitOnce("first", "ws01", "ext-codex", "codex", "合成输入")
		if err != nil {
			t.Fatal(err)
		}
		h.id = p.ID
		h.run(Frame{Kind: "open"}, "list")
		h.ok("list", `{}`, "create")
		h.ok("create", `{"handle":"term_a"}`, "before")
		if !h.b.MatchesTarget(p.Session, "ws01", "codex", "ext-codex", "/demo") && !h.b.MatchesTarget(p.Session, "ws01", "codex", "ext-codex", "/home/ws01") {
			t.Fatal("initial identity")
		}
		h.ok("before", agentBefore, "idle")
		h.ok("idle", agentIdle, "send")
		h.run(Frame{Kind: "send", Handle: "term_a", Envelope: json.RawMessage(`{"ok":false,"error":{"code":"connection_closed","data":{"orchestrationRequestId":"r1"}}}`)}, "open")
		h.now = h.now.Add(10 * time.Second)
		h.run(Frame{Kind: "open", Retry: "r1"}, "list")
		got := `{"terminals":[{"handle":"term_a","paneTitle":"` + tc.title + `","worktreePath":"` + tc.path + `"}]}`
		if tc.reuse {
			h.ok("list", got, "before")
		} else if failed := h.ok("list", got, "failed"); failed.Reason != "no-terminal" || h.b.OwnedHandle(p.Session) != "" {
			t.Fatal("mismatched pane remained usable", tc)
		}
	}
}

func TestTargetBindingNoAdoption(t *testing.T) {
	now := time.Unix(100, 0)
	makeQueue := func(agent string) (*Bridge, Receipt) {
		q := NewWithClock(func() time.Time { return now })
		p, e := q.SubmitOnce("first", "ws01", "ext-"+agent, agent, "合成输入")
		if e != nil {
			t.Fatal(e)
		}
		return q, p
	}
	b := targetBackend(t, `{}`)
	qa, pa := makeQueue("codex")
	qb, pb := makeQueue("claude")
	if pa.ID != pb.ID || pa.Session != pb.Session {
		t.Fatal("expected independently allocated equal labels")
	}
	var turn Turn
	var fixture Fixture
	if e := b.RestoreAccepted(qa, &fixture, pa.ID, &turn, SavedScreen{Handle: "term_a", Lines: []string{}, Text: pa.Text}, now); e != ErrConflict || !qa.Ready(pa.ID) || len(b.bindings) > 0 {
		t.Fatal("restored synthetic owner", e)
	}
	if _, e := b.Step(qa, now, pa.ID, &turn, Frame{Kind: "open"}); e != nil {
		t.Fatal(e)
	}
	if _, e := b.Next(qb, pb.ID, &Turn{}, now); e != ErrConflict {
		t.Fatal("wrong route preview", e)
	}
	if _, e := b.Step(qb, now, pb.ID, &Turn{}, Frame{Kind: "open"}); e != ErrConflict || !qb.Ready(pb.ID) {
		t.Fatal("wrong route takeover", e)
	}
}

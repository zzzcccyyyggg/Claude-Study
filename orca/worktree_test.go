package orca

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWorktreeControlFile(t *testing.T) {
	for _, tc := range []struct{ home, want string }{
		{"", "ws08"}, {"\x1c /home/hi_here-2\r\n\x1f", "hi_here-2"},
		{"/home/a", "ws08"}, {"/home/abc1234567890123", "abc1234567890123"},
		{"/home/abc12345678901234", "ws08"}, {"/home/9a", "ws08"},
		{"/home/Aa", "ws08"}, {"/home/aaa.", "ws08"}, {"/home/aa/..", "ws08"},
		{"/home/aa\u00a0", "ws08"}, {"/home/注释", "ws08"},
		{strings.Repeat("\r\n", 56) + "/home/twomore", "tw"},
		{"/home/aa" + strings.Repeat(" ", 56) + "!", "aa"},
		{"/home/aa" + strings.Repeat(" ", 56) + "中", "ws08"},
		{"/home/aa" + strings.Repeat(" ", 8183) + "中", "ws08"},
		{"/home/aa" + strings.Repeat(" ", 8184) + "中", "aa"},
	} {
		got, e := ResolveWorktree("ws08", tc.home, "")
		if e != nil || got != "path:/home/"+tc.want {
			t.Errorf("home %q: %q %v", tc.home, got, e)
		}
	}
	for _, ws := range []string{"", "ws00", "ws09", "ws1", "ws01\n", "WS01", "ws0１"} {
		if _, e := ResolveWorktree(ws, "/home/user", "branch:valid"); e != ErrInvalid {
			t.Errorf("accepted workspace %q", ws)
		}
	}
}

func TestWorktreeUnicodeAndPlans(t *testing.T) {
	p := cliReceipt()
	for _, selector := range []string{
		"path:/home/张三", "path:/a//@_./-+9", "path:/" + strings.Repeat("𠮷", 200),
		"name:项目 Ⅷ.²-é @ +_", "name: ", "name:" + strings.Repeat("甲", 80),
		"branch:feature/中文@.-+_", "branch:" + strings.Repeat("乙", 80),
	} {
		if !ValidWorktree(selector) {
			t.Fatalf("rejected %q", selector)
		}
		if got, e := ResolveWorktree("ws01", "/home/other", selector); got != selector || e != nil {
			t.Fatal("selector did not override control file")
		}
		for _, n := range []Transition{{Next: "list"}, {Next: "create"}, {Next: "send", Handle: "term_a", Retry: "retry-1"}, {Next: "close", Handle: "term_a"}} {
			want, e := CLIPlanFor(p, n, "codex -m demo")
			if e != nil {
				t.Fatal(e)
			}
			if n.Next == "create" {
				if want.Args[4] != "path:/home/ws01" {
					t.Fatal("default path changed")
				}
				want.Args[4] = selector
			}
			got, e := CLIPlanForWorktree(p, n, "codex -m demo", selector)
			if e != nil || !slices.Equal(got.Args, want.Args) || got.TimeoutMS != want.TimeoutMS {
				t.Fatal("incorrect plan", n.Next, e)
			}
		}
	}
	if ValidWorktree("") {
		t.Fatal("explicit empty selector")
	}
	for _, bad := range []string{"path:/", "path:x", "path:/a b", "name:", "branch:", "name:a/b", "branch:a b",
		"name:e\u0301", "name:😊", "name:foo\n", "name:\x00", "name:\xff", "branch:--x;other", "Path:/a", " name:x",
		"path:/" + strings.Repeat("𠮷", 201), "name:" + strings.Repeat("甲", 81), "branch:" + strings.Repeat("乙", 81)} {
		if ValidWorktree(bad) {
			t.Errorf("accepted %q", bad)
		}
		if v, e := ResolveWorktree("ws08", "/home/user", bad); v != "" || e != ErrInvalid {
			t.Fatal("invalid explicit selector fell back to home")
		}
		if _, e := CLIPlanForWorktree(p, Transition{Next: "list"}, "", bad); e != ErrInvalid {
			t.Fatal("accepted invalid plan")
		}
		if _, e := NewIsolatedBackendAt(bad); e != ErrInvalid {
			t.Fatal("invalid backend")
		}
	}
}

func TestWorktreeProcessCopy(t *testing.T) {
	_, original := cliImage(t)
	const selector = "name:中文 Ⅲ"
	a, e := original.WithWorktree(selector)
	if e != nil || a == original {
		t.Fatal("binding", e)
	}
	b, e := a.WithWorktree("branch:feature/demo")
	if e != nil || b == a {
		t.Fatal("second binding", e)
	}
	d, e := b.WithWorktree("")
	if e != nil || d == b {
		t.Fatal("default binding", e)
	}
	if v, e := a.WithWorktree("path:/a b"); e != ErrInvalid || v != nil {
		t.Fatal("bad selector accepted")
	}
	for c, want := range map[*CLIProcess]string{original: "path:/home/ws01", a: selector, b: "branch:feature/demo", d: "path:/home/ws01"} {
		frame, e := c.Call(context.Background(), cliReceipt(), Transition{Next: "create"}, "")
		var v struct{ Args []string }
		if e != nil || json.Unmarshal(frame.Envelope, &v) != nil || len(v.Args) != 11 || v.Args[2] != "--worktree" || v.Args[3] != want {
			t.Fatal("bound CLI changed another instance", e, v.Args)
		}
	}
}

func worktreeHarness(t *testing.T, selector string) *backendHarness {
	t.Helper()
	h := &backendHarness{t: t, now: time.Unix(12345, 0)}
	h.q = NewWithClock(func() time.Time { return h.now })
	r, e := h.q.SubmitOnce("first", "ws01", "ext-codex", "codex", "问题")
	if e != nil {
		t.Fatal(e)
	}
	h.id = r.ID
	h.b, e = NewIsolatedBackendAt(selector)
	if e != nil {
		t.Fatal(e)
	}
	h.run(Frame{Kind: "open"}, "list")
	h.ok("list", `{"terminals":[{"handle":"term_old","title":"ext-codex","worktreePath":"/tmp/x"}]}`, "create")
	h.ok("create", `{"pane":{"handle":"term_a"}}`, "before")
	return h
}

func TestWorktreeOwnerAndRelist(t *testing.T) {
	for _, sel := range []string{"", "path:/home/team", "name:团队", "branch:topic/a"} {
		h := worktreeHarness(t, sel)
		session := h.turn.receipt.Session
		want := "/project/团队 A"
		switch sel {
		case "":
			want = "/home/ws01"
		case "path:/home/team":
			want = "/home/team"
		}
		match := func(path string) bool { return h.b.MatchesWorktree(session, "ws01", path) }
		if h.b.MatchesWorktree(session, "ws02", "/other") || h.b.MatchesWorktree("unknown", "ws01", "/other") ||
			match("other") || match("/other\n") || match("") != (sel != "path:/home/team") {
			t.Fatal("binding before first observation", sel)
		}
		if !match(want) || match(want+"/other") || !match(want) || match("") != (sel == "") {
			t.Fatal("changed physical path accepted", sel)
		}
		h.ok("before", agentBefore, "idle")
		h.ok("idle", agentIdle, "send")
		h.run(Frame{Kind: "send", Handle: "term_a", Envelope: json.RawMessage(`{"ok":false,"error":{"code":"connection_closed","data":{"orchestrationRequestId":"retry-1"}}}`)}, "open")
		h.now = h.now.Add(10 * time.Second)
		h.run(Frame{Kind: "open", Retry: "retry-1"}, "list")
		v := h.ok("list", `{"terminals":[{"handle":"term_a","title":"ext-codex","worktreePath":"/unrelated"}]}`, "failed")
		if v.Reason != "no-terminal" || h.b.OwnedHandle(session) != "" || match(want) {
			t.Fatal("mismatched terminal reused", sel)
		}
	}
}

func TestWorktreeAcrossRelaunch(t *testing.T) {
	h := worktreeHarness(t, "branch:topic/demo")
	session := h.turn.receipt.Session
	if !h.b.MatchesWorktree(session, "ws01", "/project/one") {
		t.Fatal("first observation")
	}
	h.ok("before", agentBefore, "idle")
	h.ok("idle", agentIdle, "send")
	h.ok("send", agentSent, "wait")
	h.ok("wait", agentIdle, "after")
	h.ok("after", `{"terminal":{"tail":["› 问题","• 答复","90% context left"]}}`, "completed")
	if h.b.Relaunch(session, false) != "close-failed" || h.b.MatchesWorktree(session, "ws01", "/project/one") {
		t.Fatal("retired handle accepted")
	}
	r, e := h.q.SubmitOnce("second", "ws01", "ext-codex", "codex", "下一个")
	if e != nil || r.Session != session {
		t.Fatal("second request", e)
	}
	h.id, h.turn = r.ID, Turn{}
	h.run(Frame{Kind: "open"}, "list")
	h.ok("list", agentList, "create")
	h.ok("create", `{"pane":{"handle":"term_next"}}`, "before")
	if h.b.MatchesWorktree(session, "ws01", "/project/two") || !h.b.MatchesWorktree(session, "ws01", "/project/one") {
		t.Fatal("session lost physical path after replacement")
	}
	h.b.Forget(session)
	if h.b.MatchesWorktree(session, "ws01", "/project/one") {
		t.Fatal("forgotten owner accepted")
	}
}

func TestWorktreeOfflineTerminals(t *testing.T) {
	const selector = "path:/home/demo"
	var f Fixture
	var w OfflineTerminals
	p := cliReceipt()
	p.Position, p.ID, p.Session = 1, "req-1", "session-1"
	prep := func(n Transition, sel string) TerminalRequest {
		t.Helper()
		q, e := f.PrepareCLIAt(p, n, "codex -m example", sel, AssistantInput{}, false)
		if e != nil || q.Worktree != sel || q.Route.Text != "" {
			t.Fatal("prepare", e)
		}
		return q
	}
	reject := func(q TerminalRequest) {
		t.Helper()
		before := w.Stats()
		if _, e := w.Call(q); e == nil || before != w.Stats() {
			t.Fatal("worker accepted tampering", q.Need.Next)
		}
	}
	create := Transition{Next: "create"}
	if _, e := f.PrepareCLIAt(p, create, "", "invalid", AssistantInput{}, false); e != ErrInvalid {
		t.Fatal("invalid selector")
	}
	bad := prep(create, selector)
	bad.Plan.Args[4] = "name:wrong"
	reject(bad)
	bad = prep(create, selector)
	bad.Plan.Args[8] = "codex --other"
	reject(bad)
	if _, e := w.Call(prep(Transition{Next: "list"}, selector)); e != nil {
		t.Fatal(e)
	}
	reject(prep(create, "branch:other"))
	frame, e := w.Call(prep(create, selector))
	if e != nil || f.BindCreated(p, frame) != nil {
		t.Fatal("create", e)
	}
	list, e := w.Call(prep(Transition{Next: "list"}, selector))
	listed := DecodeEnvelope("list", list.Envelope).Terminals
	if e != nil || len(listed) != 1 || listed[0].Worktree != "/home/demo" {
		t.Fatal("path observation", e)
	}
	send := Transition{Next: "send", Handle: listed[0].Handle}
	reject(prep(send, ""))
	if _, e := w.Call(prep(send, selector)); e != nil {
		t.Fatal(e)
	}
	wait := Transition{Next: "wait", Handle: send.Handle}
	reject(prep(wait, "name:changed"))
	if _, e := w.Call(prep(wait, selector)); e != nil {
		t.Fatal(e)
	}
	if !w.Release(p.Session, p.ID) {
		t.Fatal("release")
	}
	reject(prep(Transition{Next: "list"}, "path:/other"))
	q := NewWithClock(time.Now)
	if _, e := q.SubmitOnce("request", p.Workspace, p.Sender, p.Agent, p.Text); e != nil {
		t.Fatal(e)
	}
	if raw, e := q.Snapshot(); e != nil || bytes.Contains(raw, []byte(selector)) {
		t.Fatal("selector in queue")
	}
}

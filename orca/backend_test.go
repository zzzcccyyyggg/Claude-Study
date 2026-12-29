package orca

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDecodeOrcaEnvelopes(t *testing.T) {
	for _, tc := range []struct{ kind, body, why string }{
		{"send", "not JSON", "unreachable"}, {"list", `{}`, "unreachable"},
		{"wait", `{"ok":false,"error":{"message":" Timeout "}}`, ""},
		{"list", `{"ok":false,"error":{"code":"terminal_unavailable"}}`, "no-terminal"},
		{"create", `{"ok":false,"error":{"code":"terminal_unavailable"}}`, "rejected"},
		{"send", `{"ok":false,"error":{"code":"bad_request"}}`, "rejected"},
		{"send", `{"ok":true,"result":{"send":{"accepted":false}}}`, "rejected"},
		{"send", `{"ok":true,"result":{"send":{"accepted":true,"prompt":{"stages":[]}}}}`, "busy"},
		{"send", `{"ok":true,"result":{"send":{"accepted":true,"prompt":{"observation":"incarnation_replaced"}}}}`, "no-terminal"},
		{"send", `{"ok":true,"result":{"send":{"accepted":true,"prompt":{"provider":"old-host"}}}}`, ""},
		{"read", `{"ok":true,"result":{"terminal":{"status":"exited"}}}`, "no-terminal"},
		{"read", `{"ok":true,"result":{"terminal":{"source":"output"}}}`, "unreachable"},
	} {
		if v := DecodeEnvelope(tc.kind, []byte(tc.body)); v.Why != tc.why {
			t.Error(tc, v)
		}
	}
	for _, tc := range []struct{ body, want string }{
		{`{"left":{"handle":"term_1"},"right":{"handle":"term_2"}}`, "term_1"},
		{`{"left":{"handle":"term_1"},"handle":"term_2"}`, "term_2"},
		{`{"a":{"b":{"c":{"handle":"term_A"}}}}`, "term_A"},
		{`{"a":{"b":{"c":{"d":{"handle":"term_A"}}}}}`, ""},
		{`{"a":[{"handle":"term_A"}]}`, ""},
	} {
		if got := nestedHandle([]byte(tc.body), 3); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	v := DecodeEnvelope("list", []byte(`{"ok":true,"result":{"terminals":[null,{"handle":"term_a","paneTitle":"A","title":"B"},{"handle":"term_b","title":"C","connected":false}]}}`))
	if len(v.Terminals) != 2 || v.Terminals[0].Title != "A" || !v.Terminals[0].Connected || v.Terminals[1].Connected {
		t.Fatal(v)
	}
}

type backendHarness struct {
	t    *testing.T
	now  time.Time
	b    Backend
	turn Turn
	q    *Bridge
	id   string
}

func newHarness(t *testing.T) *backendHarness {
	h := &backendHarness{t: t, now: time.Unix(12345, 0)}
	h.q = NewWithClock(func() time.Time { return h.now })
	r, e := h.q.SubmitOnce("m1", "work", "ext-codex", "codex", "进度")
	if e != nil {
		t.Fatal(e)
	}
	h.id = r.ID
	return h
}
func (h *backendHarness) run(f Frame, want string) Transition {
	h.t.Helper()
	r, e := h.b.Step(h.q, h.now, h.id, &h.turn, f)
	if want == "refuse" {
		if e == nil {
			h.t.Fatal(f.Kind, "accepted unexpectedly", r)
		}
	} else if e != nil || r.Next != want {
		h.t.Fatal(f.Kind, r, e, want)
	}
	return r
}
func (h *backendHarness) ok(kind, raw, want string) Transition {
	h.t.Helper()
	handle := "term_a"
	if kind == "list" || kind == "relist" || kind == "create" {
		handle = ""
	}
	return h.run(Frame{Kind: kind, Handle: handle, Envelope: json.RawMessage(`{"ok":true,"result":` + raw + `}`)}, want)
}

const agentList = `{"terminals":[{"handle":"term_a","title":"ext-codex"}]}`
const agentBefore = `{"terminal":{"handle":"term_a","tail":["› Ask Codex to do anything","90% context left"]}}`
const agentIdle = `{"wait":{"satisfied":true}}`
const agentSent = `{"send":{"accepted":true,"prompt":{"stages":["turn_started"]}}}`

func (h *backendHarness) prepare() {
	h.run(Frame{Kind: "open"}, "list")
	h.ok("list", agentList, "before")
	h.ok("before", agentBefore, "idle")
	h.ok("idle", agentIdle, "send")
}
func TestLongNonASCIIRetrySurvivesRestore(t *testing.T) {
	h := newHarness(t)
	h.prepare()
	retry := strings.Repeat("号", 200)
	v := h.run(Frame{Kind: "send", Handle: "term_a", Envelope: json.RawMessage(`{"ok":false,"error":{"code":"runtime_timeout","data":{"orchestrationRequestId":"` + retry + `"}}}`)}, "open")
	if v.Retry != retry {
		t.Fatal("lost retry receipt")
	}
	raw, e := h.q.Snapshot()
	if e != nil {
		t.Fatal(e)
	}
	q, e := RestoreWithClock(raw, func() time.Time { return h.now })
	if e != nil {
		t.Fatal(e)
	}
	p, ok := q.Progress(h.id)
	if !ok || p.RetryID != retry || p.Phase != "sending" || q.Ready(h.id) {
		t.Fatal(p)
	}
}

func TestBackendRetryAndWait(t *testing.T) {
	h := newHarness(t)
	h.prepare()
	lost := h.run(Frame{Kind: "send", Handle: "term_a", Envelope: json.RawMessage(`{"ok":false,"error":{"code":"connection_closed","data":{"orchestrationRequestId":"r1"}}}`)}, "open")
	if lost.Delay != 10 || lost.Retry != "r1" {
		t.Fatal(lost)
	}
	h.run(Frame{Kind: "open", Retry: "r1"}, "refuse")
	h.now = h.now.Add(10 * time.Second)
	h.run(Frame{Kind: "open", Retry: "r2"}, "refuse")
	h.run(Frame{Kind: "open", Retry: "r1"}, "list")
	h.ok("list", agentList, "before")
	h.ok("before", agentBefore, "send")
	h.ok("send", agentSent, "refuse")
	f := Frame{Kind: "send", Handle: "term_a", Retry: "r1", Envelope: json.RawMessage(`{"ok":true,"result":{"send":{"accepted":true,"prompt":{"requestId":"r1","stages":["turn_started"]}}}}`)}
	if v := h.run(f, "wait"); v.Signal != "started" {
		t.Fatal(v)
	}
	h.run(f, "refuse")
	h.run(Frame{Kind: "wait", Handle: "term_b", Envelope: json.RawMessage(`{"ok":true}`)}, "refuse")
	h.run(Frame{Kind: "wait", Handle: "term_a", Envelope: json.RawMessage(`{"ok":false,"error":{"code":"timeout"}}`)}, "wait")
	blocked := `{"wait":{"satisfied":false,"blockedReason":"agent-approval-prompt"}}`
	if v := h.ok("wait", blocked, "wait"); v.Signal != "blocked" || v.Delay != 10 {
		t.Fatal(v)
	}
	h.ok("wait", agentIdle, "refuse")
	h.now = h.now.Add(10 * time.Second)
	if v := h.ok("wait", blocked, "wait"); v.Signal != "" {
		t.Fatal("repeated prompt", v)
	}
	h.now = h.now.Add(10 * time.Second)
	h.ok("wait", agentIdle, "after")
	if v := h.ok("after", agentBefore, "wait"); v.Delay != 3 {
		t.Fatal(v)
	}
	h.now = h.now.Add(3 * time.Second)
	h.ok("wait", agentIdle, "after")
	h.ok("after", `{"terminal":{"handle":"term_b","tail":["wrong"]}}`, "refuse")
	h.ok("after", `{"terminal":{"tail":["› 进度","• 已完成。","  共两个文件。","─ Worked for 3s","› Ask Codex to do anything","90% context left"]}}`, "completed")
	r, ok := h.q.Peek()
	if !ok || r.Text != "已完成。\n共两个文件。" {
		t.Fatal(r)
	}
	h.ok("after", agentBefore, "refuse")
}

func TestBackendStartupAndLostConnection(t *testing.T) {
	h := newHarness(t)
	h.run(Frame{Kind: "open"}, "list")
	h.ok("list", `{}`, "create")
	h.ok("create", `{}`, "relist")
	h.ok("relist", agentList, "before")
	if v := h.ok("before", `{"terminal":{"tail":["loading"]}}`, "before"); v.Delay != 2 {
		t.Fatal(v)
	}
	h.now = h.now.Add(2 * time.Second)
	h.ok("before", agentBefore, "idle")
	h.ok("idle", agentIdle, "send")
	if v := h.ok("send", `{"send":{"accepted":true,"prompt":{"provider":"old-host"}}}`, "wait"); v.Signal != "delivered" {
		t.Fatal(v)
	}
	network := Frame{Kind: "wait", Handle: "term_a", Envelope: json.RawMessage(`{"ok":false,"error":{"code":"runtime_timeout"}}`)}
	h.run(network, "probe")
	h.ok("probe", agentBefore, "wait")
	h.run(network, "probe")
	network.Kind = "probe"
	if v := h.run(network, "wait"); v.Delay != 10 {
		t.Fatal(v)
	}
	if p, _ := h.q.Progress(h.id); p.Phase != "sent" {
		t.Fatal(p)
	}
	h.now = h.now.Add(3 * time.Minute)
	if v := h.ok("wait", `{"wait":{"satisfied":false}}`, "wait"); v.Signal != "waiting" {
		t.Fatal(v)
	}
	h.ok("wait", `{"wait":{"status":"exited"}}`, "failed")
	r, found := h.q.Peek()
	if !found || r.Kind != "error" || !strings.Contains(r.Text, "no-terminal") {
		t.Fatal(r)
	}
}

func TestBackendAmbiguousTerminalAndRetryBinding(t *testing.T) {
	h := newHarness(t)
	h.run(Frame{Kind: "open", Mode: "attach"}, "list")
	h.ok("list", `{"terminals":[{"title":"1 Ext-Codex","handle":"term_a"},{"title":"2 ext-codex","handle":"term_b"}]}`, "failed")
	h = newHarness(t)
	h.prepare()
	v := h.ok("send", `{"send":{"accepted":true,"prompt":{"observation":"permission","requestId":"x"}}}`, "open")
	if v.Retry != "x" || v.Reason != "blocked" {
		t.Fatal(v)
	}
	h.now = h.now.Add(12 * time.Second)
	h.run(Frame{Kind: "open", Retry: "x"}, "list")
	h.ok("list", `{"terminals":[{"title":"ext-codex","handle":"term_b"}]}`, "failed")
}

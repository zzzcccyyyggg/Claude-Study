package orca

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTerminalWorkerContract(t *testing.T) {
	var fixture Fixture
	var worker OfflineTerminals
	p := Receipt{ID: "request", Session: "session", Agent: "codex", Sender: "ext-codex", Workspace: "ws01", Position: 1, Text: "请检查 " + strings.Repeat("附件", 30)}
	prep := func(n Transition, a AssistantInput, resume bool) TerminalRequest {
		t.Helper()
		q, e := fixture.PrepareCLI(p, n, "codex -m example", a, resume)
		if e != nil || q.Route.Text != "" {
			t.Fatal(e)
		}
		return q
	}
	empty := AssistantInput{}
	create := prep(Transition{Next: "create"}, empty, false)
	frame, e := worker.Call(create)
	if e != nil || fixture.BindCreated(p, frame) != nil || fixture.BindCreated(p, frame) == nil {
		t.Fatal("create or duplicate binding")
	}
	handle := DecodeEnvelope("create", frame.Envelope).Handle
	send := Transition{Next: "send", Handle: handle}
	initial := prep(send, empty, false)
	for range 2 {
		if _, e := worker.Call(initial); e != nil {
			t.Fatal(e)
		}
	}
	if worker.Stats() != (TerminalStats{Calls: 3, Sends: 1}) {
		t.Fatal(worker.Stats())
	}
	wait := Transition{Next: "wait", Handle: handle}
	answer := AssistantInput{Answer: "已收到"}
	good := prep(wait, answer, false)
	if good.Observe.Answer != "ready" {
		t.Fatal("answer forwarded before screen read")
	}
	for _, change := range []func(*TerminalRequest){
		func(q *TerminalRequest) { q.Plan.TimeoutMS++ },
		func(q *TerminalRequest) { q.Plan.Args = append(q.Plan.Args, "--json") },
		func(q *TerminalRequest) { q.Route.Workspace = "ws02" },
		func(q *TerminalRequest) { q.Route.ID = "different" },
		func(q *TerminalRequest) { q.Route.Session = "different" },
		func(q *TerminalRequest) { q.State.Handle = "term_another" },
		func(q *TerminalRequest) { q.Route.Text = "extra" },
		func(q *TerminalRequest) { q.Plan.Args[6] = "改写后的内容" },
		func(q *TerminalRequest) { q.Observe = answer },
		func(q *TerminalRequest) { q.Resume = "unexpected" },
		func(q *TerminalRequest) { q.Need.Retry = "other"; *q = prep(q.Need, empty, false) },
	} {
		q := prep(send, empty, false)
		change(&q)
		if _, e := worker.Call(q); e == nil {
			t.Fatal("modified request accepted")
		}
	}
	if _, e := worker.Call(good); e != nil {
		t.Fatal(e)
	}
	var resumed OfflineTerminals
	if _, e := resumed.Call(good); e == nil {
		t.Fatal("unconfirmed wait")
	}
	recovery := prep(wait, answer, true)
	if len([]rune(recovery.Resume)) != 40 {
		t.Fatal("anchor length")
	}
	if _, e := resumed.Call(recovery); e != nil {
		t.Fatal(e)
	}
	if _, e := resumed.Call(recovery); e == nil {
		t.Fatal("second recovery")
	}
	if _, e := resumed.Call(initial); e == nil {
		t.Fatal("duplicate submission following recovery")
	}
	after := Transition{Next: "after", Handle: handle}
	q := prep(after, answer, false)
	want, e := fixture.Frame(time.Time{}, p, after, answer)
	if e != nil {
		t.Fatal(e)
	}
	for _, r := range []*OfflineTerminals{&worker, &resumed} {
		got, e := r.Call(q)
		if e != nil || !reflect.DeepEqual(got, want) || bytes.Contains(got.Envelope, []byte(p.Text)) {
			t.Fatal("incorrect projection", e)
		}
		if r.Release(p.Session, "another") || !r.Release(p.Session, p.ID) || r.Release(p.Session, p.ID) {
			t.Fatal("release")
		}
	}
	if resumed.Stats() != (TerminalStats{Calls: 2, Recovered: 1}) || worker.Stats() != (TerminalStats{Calls: 5, Sends: 1}) {
		t.Fatal("bad counters")
	}
}

func TestOfflineTerminalsIndependentSelectors(t *testing.T) {
	var worker, restored OfflineTerminals
	var f Fixture
	type target struct {
		p            Receipt
		tree, handle string
	}
	entries := []target{
		{Receipt{ID: "req-a", Session: "a", Workspace: "ws01", Agent: "claude", Sender: "ext-claude", Position: 1, Text: "问题甲"}, "branch:演示", ""},
		{Receipt{ID: "req-b", Session: "b", Workspace: "ws01", Agent: "codex", Sender: "ext-codex", Position: 1, Text: "问题乙"}, "name:资料 二", ""},
		{Receipt{ID: "req-g", Session: "g", Workspace: "ws01", Agent: "codex", Sender: "ext-codex-g1", Position: 1, Text: "组内问题"}, "path:/home/team", ""},
	}
	prepare := func(v target, kind string, recover bool) TerminalRequest {
		t.Helper()
		n := Transition{Next: kind}
		if kind != "list" && kind != "create" {
			n.Handle = v.handle
		}
		q, err := f.PrepareCLIAt(v.p, n, v.p.Agent, v.tree, AssistantInput{Answer: "收到"}, recover)
		if err != nil {
			t.Fatal(kind, err)
		}
		return q
	}
	call := func(w *OfflineTerminals, q TerminalRequest) Frame {
		t.Helper()
		got, e := w.Call(q)
		if e != nil {
			t.Fatalf("%s %s: %v", q.Route.Sender, q.Need.Next, e)
		}
		return got
	}
	reject := func(w *OfflineTerminals, q TerminalRequest) {
		t.Helper()
		before := w.Stats()
		if _, e := w.Call(q); e == nil || w.Stats() != before {
			t.Fatalf("accepted modified %s on %s", q.Need.Next, q.Route.Sender)
		}
	}
	for i := range entries {
		v := &entries[i]
		call(&worker, prepare(*v, "list", false))
		frame := call(&worker, prepare(*v, "create", false))
		if e := f.BindCreated(v.p, frame); e != nil {
			t.Fatal(e)
		}
		v.handle = DecodeEnvelope("create", frame.Envelope).Handle
		call(&worker, prepare(*v, "before", false))
		call(&worker, prepare(*v, "send", false))
	}
	for i := len(entries) - 1; i >= 0; i-- {
		v := entries[i]
		call(&restored, prepare(v, "wait", true))
		for _, w := range []*OfflineTerminals{&worker, &restored} {
			bad := prepare(v, "wait", false)
			bad.Worktree = entries[(i+1)%len(entries)].tree
			reject(w, bad)
			call(w, prepare(v, "wait", false))
			call(w, prepare(v, "after", false))
			if !w.Release(v.p.Session, v.p.ID) {
				t.Fatal("release", v.p.Sender)
			}
			bad = prepare(v, "list", false)
			bad.Worktree = "path:/home/else"
			reject(w, bad)
		}
	}
	if worker.Stats().Sends != 3 || restored.Stats().Recovered != 3 || restored.Stats().Sends != 0 {
		t.Fatal(worker.Stats(), restored.Stats())
	}
	for _, v := range entries {
		v.p.ID += "-next"
		frame := call(&worker, prepare(v, "list", false))
		items := DecodeEnvelope("list", frame.Envelope).Terminals
		path, _ := strings.CutPrefix(v.tree, "path:")
		if !strings.HasPrefix(v.tree, "path:") {
			path = ""
		}
		if len(items) != 1 || items[0].Handle != v.handle || items[0].Worktree != path {
			t.Fatal("incorrect terminal listing", items)
		}
		call(&worker, prepare(v, "send", false))
		if !worker.Release(v.p.Session, v.p.ID) {
			t.Fatal("new turn release")
		}
	}
	// No outstanding sends remain. The session, route and terminal are
	// still bound until the controller starts a replacement worker.
	a, b := entries[0], entries[1]
	bad := prepare(a, "list", false)
	bad.State.Handle = b.handle
	reject(&worker, bad)
	bad = prepare(a, "list", false)
	bad.State.Previous = []string{b.handle}
	reject(&worker, bad)
	bad = prepare(a, "list", false)
	bad.Route.Session = "new-session"
	bad.State.Handle = ""
	reject(&worker, bad)
	bad = prepare(b, "list", false)
	bad.Route.Session = a.p.Session
	bad.Worktree = a.tree
	bad.State.Handle = ""
	reject(&worker, bad)
	other := a
	other.p.Workspace, other.p.Session = "ws02", "another"
	reject(&worker, prepare(other, "list", false))

	// A model change can leave the previous terminal in the list. A new
	// terminal on that same route and selector remains valid.
	f.Relaunch(a.p.Session, false)
	call(&worker, prepare(a, "list", false))
	frame := call(&worker, prepare(a, "create", false))
	if err := f.BindCreated(a.p, frame); err != nil {
		t.Fatal(err)
	}
	listing := call(&worker, prepare(a, "list", false))
	if got := DecodeEnvelope("list", listing.Envelope).Terminals; len(got) != 2 || got[0].Handle != a.handle || got[1].Handle == a.handle {
		t.Fatal("replacement", got)
	}
	bad = prepare(b, "list", false)
	bad.State.Handle = a.handle
	reject(&worker, bad)
}

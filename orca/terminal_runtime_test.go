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

package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"wscompute/orca"
	"wscompute/workspace"
)

// A station receipt is still present when the handoff queue recovers.
// Record the same automatic event as the store and replay it after collection.
func TestZoneAutoRecoveryWithStationJob(t *testing.T) {
	for _, op := range []string{"act", "compute"} {
		t.Run(op, func(t *testing.T) {
			f := collectionStart(t, false)
			id, job := newJobRequest(f, op == "compute")
			z := f.z
			p, ok := z.queue.Progress(id)
			if !ok || op == "act" && p.Phase != "sending" || op == "compute" && p.Phase != "sent" {
				t.Fatal(p)
			}
			if got, err := z.recoverUncertain(t.Context()); err != nil || got != nil {
				t.Fatal("a pending station job alone needs no warning", got, err)
			}
			next := f.send(dispatchMsg("next", "@codex 仍需排队"), "forward")["id"].(string)
			unknown := f.send(dispatchMsg("uncertain", "@claude 提交中断"), "forward")["id"].(string)
			dispatchFrame(f, unknown, "open", "list", "")
			f.reject(zoneInput{Op: "recover"})
			f.reject(zoneInput{Op: "auto-recover"})
			before := z.zoneRoute
			got, err := z.recoverUncertain(t.Context())
			want := row{"action": "auto-recovered", "requests": []string{unknown}}
			if err != nil || !reflect.DeepEqual(got, want) || z.zoneRoute != before {
				t.Fatal(got, err)
			}
			z.history.append(zoneRecord{Dispatch: true, Revision: zoneRevision, Request: zoneInput{Op: "auto-recover"}, Result: rowHash(got)})
			if got, err = z.recoverUncertain(t.Context()); err != nil || got != nil {
				t.Fatal("repeat recovery produced a second warning", got, err)
			}
			if current, ok := z.queue.Progress(id); !ok || current != p || z.queue.Ready(next) || z.findStationJob(job) != z.turns[id] {
				t.Fatal("lost the station receipt or unlocked its queue", current)
			}
			f.reject(zoneInput{Op: "recover"})
			f.reject(zoneInput{Op: op, ID: id, Task: "自检", Mode: "background"})
			f.reject(zoneInput{Op: "act", ID: next, Answer: "抢答"})
			f.reject(zoneInput{Op: "wait", ID: unknown})
			note := f.send(zoneInput{Op: "peek"}, "outbox")
			if note["request"] != unknown || !strings.Contains(strings.Join(note["parts"].([]string), ""), "无法确认") {
				t.Fatal(note)
			}
			f.confirm(note)
			f.reject(zoneInput{Op: "peek"})
			wait := zoneInput{Op: "wait", ID: job}
			if claimed := f.send(wait, "completed"); claimed["id"] != id || claimed["job"] != job {
				t.Fatal(claimed)
			}
			f.reject(wait)
			if op == "compute" {
				f.send(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}}, "assistant")
			}
			final := f.send(zoneInput{Op: "peek"}, "outbox")
			if final["request"] != id || !strings.Contains(strings.Join(final["parts"].([]string), ""), "自检") {
				t.Fatal(final)
			}
			n := len(z.history.Events)
			f.restart()
			if len(f.z.history.Events) != n || len(f.z.slots) != 0 || !f.z.queue.Ready(next) {
				t.Fatal("replay started a worker or changed the pending queue")
			}
			f.reject(wait)
			f.confirm(final)
			f.restart()
			f.reject(zoneInput{Op: "peek"})
		})
	}
}

// Both workspaces use slot one, the same chat and upstream message IDs.
// Keep one route stopped while its station and direct submission survive.
func TestZoneAutoRecoveryInactiveStationJob(t *testing.T) {
	p := newTestSupervisor(t, false)
	step := func(q zoneInput, action string) row {
		t.Helper()
		return supervisedStep(t, p, q, action)
	}
	panel := func(suffix, body string) {
		t.Helper()
		req := &panelRequest{Method: "POST", Path: "/api/workspaces" + suffix}
		if body != "" {
			req.Body = json.RawMessage(body)
		}
		if got := step(zoneInput{Op: "panel-api", API: req}, "panel-api"); got["ok"] != true {
			t.Fatal(got)
		}
	}
	type fixture struct{ work, id, job, unknown string }
	prepare := func(work string, via bool) fixture {
		t.Helper()
		id := step(collectionMsg("same-request"), "forward")["id"].(string)
		op := "act"
		if via {
			step(assistCommand(id, ""), "assistant")
			op = "compute"
		}
		job := step(zoneInput{Op: op, ID: id, Task: "自检", Mode: "background"}, "submitted")["job"].(string)
		u := step(dispatchMsg("same-unknown", "@claude 提交中断"), "forward")["id"].(string)
		step(zoneInput{Op: "backend", ID: u, Backend: &orca.Frame{Kind: "open"}}, "backend")
		return fixture{work, id, job, u}
	}
	a := prepare("ws01", false)
	panel("/ws02/stop", "")
	panel("", `{"name":"工作乙"}`)
	panel("", `{"name":"通讯乙","role":"comm","target":"ws03"}`)
	stations := []workspace.Station{{Slot: 1, Online: true}}
	step(zoneInput{Op: "stations", ID: "ws03", Stations: &stations}, "stations")
	b := prepare("ws03", true)
	if a.id == b.id || a.job == b.job || a.unknown == b.unknown {
		t.Fatal(a, b)
	}
	// Only the first restart should commit the automatic recovery record.
	prior := p.committed
	for i := 0; i < 2; i++ {
		old := p.child
		got := step(zoneInput{Op: "restart-workspace"}, "restarted")
		if p.child == old || got["stations"] != float64(2) || got["jobs"] != float64(2) || (prior != p.committed) != (i == 0) {
			t.Fatal("unexpected change during handover", got)
		}
		prior = p.committed
	}
	confirm := func(id, word string) {
		t.Helper()
		out := step(zoneInput{Op: "peek"}, "outbox")
		if out["request"] != id || !strings.Contains(fmt.Sprint(out["parts"]), word) {
			t.Fatal(out)
		}
		ack := zoneInput{Op: "ack", ID: out["id"].(string)}
		step(ack, "ack")
		step(ack, "error")
		step(zoneInput{Op: "peek"}, "error")
	}
	collect := func(here, other fixture) {
		t.Helper()
		step(zoneInput{Op: "recover"}, "error")
		step(zoneInput{Op: "wait", ID: other.job}, "error")
		confirm(here.unknown, "无法确认")
		wait := zoneInput{Op: "wait", ID: here.job}
		result := step(wait, "completed")
		requests, _ := result["requests"].([]any)
		if result["id"] != here.id || result["work"] != here.work || result["job"] != here.job || len(requests) == 0 {
			t.Fatal("wrong binding or missing station trace", result)
		}
		for _, op := range requests {
			if op != "wait" {
				t.Fatal("self-test collection must only poll the original job", requests)
			}
		}
		step(wait, "error")
		if here == b {
			step(zoneInput{Op: "assistant", ID: here.id, Assistant: &assistantInput{UseResult: true}}, "assistant")
		}
		confirm(here.id, "自检")
	}
	collect(b, a)
	panel("/ws04/stop", "")
	panel("/ws02/start", "")
	collect(a, b)
	if got := step(zoneInput{Op: "restart-workspace"}, "restarted"); got["jobs"] != float64(0) {
		t.Fatal(got)
	}
	step(zoneInput{Op: "peek"}, "error")
}

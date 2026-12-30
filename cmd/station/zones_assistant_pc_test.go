package main

import (
	"reflect"
	"strings"
	"testing"
)

func pcObservation(sent row, args ...string) zoneInput {
	origin, _ := sent["origin"].(string)
	return zoneInput{Op: "assistant-pc", ID: sent["id"].(string), PC: &assistantPCInput{
		Thread: sent["thread"].(string), Handle: sent["handle"].(string), Origin: origin, Argv: append([]string{"pc"}, args...),
	}}
}

func TestAssistantPCOnlyCurrentTurn(t *testing.T) {
	f := collectionStart(t, false)
	// A command-shaped chat cannot submit a job, even with the right prefix.
	f.send(assistMessage("a", "@codex pc run 自检 --bg"), "forward")
	first := tickSent(f)
	v := pcObservation(first, "run", "自检")
	next := f.send(assistMessage("b", "@codex 同一终端的下一条"), "forward")
	other := f.send(assistMessage("c", "@claude 另一助手"), "forward")
	f.send(assistCommand(other["id"].(string), ""), "assistant")
	n := len(f.z.history.Events)
	for _, change := range []func(*zoneInput){
		func(q *zoneInput) { q.ID = next["id"].(string) },
		func(q *zoneInput) { q.ID = other["id"].(string) },
		func(q *zoneInput) { q.PC.Thread = "ext-claude" },
		func(q *zoneInput) { q.PC.Handle = "term_foreign" },
		func(q *zoneInput) { q.PC.Origin = "unrelated" },
		func(q *zoneInput) { q.Slot = 2 },
		func(q *zoneInput) { q.PC.Argv = []string{"pc", "run", "文件校验", "data/transfer/in/other.txt"} },
		func(q *zoneInput) { q.PC.Argv = []string{"pc", "run", strings.Repeat("x", 32<<10)} },
		func(q *zoneInput) { q.Op = "status" },
		func(q *zoneInput) { q.PC = nil },
	} {
		q := pcObservation(first, "run", "自检")
		change(&q)
		f.reject(q)
	}
	if len(f.z.history.Events) != n || len(f.z.slots) != 0 {
		t.Fatal("rejected observation had effects")
	}
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}})
	f.reject(v)
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Restart: true}})
	got := f.send(v, "completed")
	if got["slot"] != 1 || got["task"] != "自检" || got["id"] != v.ID {
		t.Fatal(got)
	}
	last := f.z.history.Events[len(f.z.history.Events)-1]
	if !reflect.DeepEqual(last.Request, zoneInput{Op: "compute", ID: v.ID, Task: "自检"}) || last.Outcome == nil {
		t.Fatal(last)
	}
	f.reject(v)
	f.restart()
	f.reject(v)
	if len(f.z.slots) != 0 {
		t.Fatal("replayed work")
	}
	take := zoneInput{Op: "assistant", ID: v.ID, Assistant: &assistantInput{UseResult: true}}
	if got := f.send(take, "assistant"); got["next"] != "completed" {
		t.Fatal(got)
	}
	if r := f.send(assistCommand(next["id"].(string), ""), "assistant"); r["handle"] != first["handle"] {
		t.Fatal(r)
	}
	f.reject(v)
}

func TestAssistantPCBackgroundAndCancel(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		f := collectionStart(t, false)
		f.send(collectionMsg("pc"), "forward")
		sent := tickSent(f)
		command := pcObservation(sent, "--站", "2", "run", "--bg", "自检")
		f.reject(command)
		f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
		result := f.send(command, "submitted")
		job := result["job"].(string)
		if result["slot"] != 2 || result["id"] != command.ID || job == "" {
			t.Fatal(result)
		}
		f.reject(command)
		f.reject(pcObservation(sent, "cancel", command.ID))
		f.reject(pcObservation(sent, "--站", "3", "wait", job))
		f.reject(zoneInput{Op: "wait", ID: job, Slot: 2})
		if cancel {
			// Cancel can race an already completed task, as in the CLI.
			if r := f.send(pcObservation(sent, "cancel", job), "cancel"); r["job"] != job || r["slot"] != 2 {
				t.Fatal(r)
			}
		}
		f.send(zoneInput{Op: "unlink"}, "unlinked")
		wait := pcObservation(sent, "--站", "1", "wait", job)
		f.reject(wait)
		f.send(zoneInput{Op: "link"}, "linked")
		r, e := f.z.event(t.Context(), wait)
		if e != nil || r["job"] != job || r["slot"] != 2 || r["id"] != command.ID || r["action"] != "completed" && !(cancel && r["action"] == "cancelled") {
			t.Fatal(r, e)
		}
		f.reject(wait)
		f.reject(command)
		f.restart()
		f.reject(wait)
		if len(f.z.slots) != 0 || f.z.hasPendingJob() {
			t.Fatal("wait recreated a job")
		}
	}
}

func TestAssistantPCImportedOrigin(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("question"), "forward")
	tickSent(f)
	tree, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	sent := g.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)[0]
	v := pcObservation(sent, "run", "自检")
	if v.PC.Origin == "" {
		t.Fatal(sent)
	}
	q := pcObservation(sent, "run", "自检")
	q.PC.Origin = ""
	g.reject(q)
	q.PC.Origin = "different"
	g.reject(q)
	g.restart()
	if r := g.send(v, "completed"); r["id"] != v.ID {
		t.Fatal(r)
	}
	g.reject(v)
	g.restart()
	g.reject(v)
}

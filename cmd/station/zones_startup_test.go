package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"wscompute/orca"
	"wscompute/wxbridge"
)

// The saved event revision selects semantics independently for every row.
// Produce old receipts with the earlier state machine and then mix in new rows.
func replayV5Startup(f *collectionFlow) {
	f.t.Helper()
	for i := range f.z.history.Events {
		if f.z.history.Events[i].DispatchDetail || f.z.history.Events[i].AllSlots {
			f.t.Fatal("modern observation in revision 5 fixture")
		}
		f.z.history.Events[i].Revision = 5
	}
	f.restart()
	if f.z.legacyStorage || f.z.legacyDispatch || f.z.legacySlotList {
		f.t.Fatal("old rules leaked into new events")
	}
}

func TestStartupMixedSplit(t *testing.T) {
	n := orca.ReplyLimit - len("[codex 3/3] ")
	answer := strings.Repeat("甲", n) + "\n" + strings.Repeat("乙", n)
	for _, partial := range []bool{false, true} {
		f := collectionStart(t, false)
		f.z.legacyStorage = true
		first := f.send(collectionMsg("initial"), "forward")["id"].(string)
		f.send(zoneInput{Op: "act", ID: first, Answer: answer}, "completed")
		peek := zoneInput{Op: "dispatch-peek"}
		item := f.send(peek, "outbox")
		parts := item["parts"].([]string)
		if len(parts) != 2 {
			t.Fatal("old presentation not reproduced")
		}
		if partial {
			expectDrain(f, deliveryObservation(item, 0, deliveryTextSeen("主控", parts[0])), "sent", false, 1500)
		}
		replayV5Startup(f)
		if !f.z.turns[first].legacySplit {
			t.Fatal("missing presentation version")
		}
		got := f.send(peek, "outbox")["parts"].([]string)
		if partial {
			if !slices.Equal(got, parts[1:]) {
				t.Fatal("partial receipt resegmented")
			}
			f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
			f.restart()
			expectDrain(f, deliveryObservation(item, 1, deliveryTextSeen("主控", parts[1])), "sent", true, 1500)
		} else {
			if !slices.Equal(got, parts) {
				t.Fatal("old receipt resegmented")
			}
			f.send(zoneInput{Op: "verify-delivery", ID: item["id"].(string), Delivery: []wxbridge.ChatEvidence{deliveryTextSeen("主控", parts[0]), deliveryTextSeen("主控", parts[1])}}, "ack")
		}
		f.restart()
		next := f.send(assistMessage("next", "@codex 新回合"), "forward")["id"].(string)
		f.send(zoneInput{Op: "act", ID: next, Answer: answer}, "completed")
		if n := len(f.send(peek, "outbox")["parts"].([]string)); n != 3 {
			t.Fatal("new reply inherited old split", n)
		}
		f.restart()
	}
}

func TestStartupMixedBefore(t *testing.T) {
	f := collectionStart(t, false)
	// This fixture predates the detailed backend failure notices.
	f.z.legacyStorage, f.z.legacyDispatch = true, true
	id := f.send(collectionMsg("previous"), "forward")["id"].(string)
	event := func(kind, handle, raw string) orca.Transition {
		t.Helper()
		frame := &orca.Frame{Kind: kind, Handle: handle, Envelope: json.RawMessage(raw)}
		return f.send(zoneInput{Op: "backend", ID: id, Backend: frame}, "backend")["state"].(orca.Transition)
	}
	old := assistCommand(id, "")
	old.Assistant.Startup = "loading"
	f.reject(old)
	event("open", "", "")
	event("list", "", `{"ok":true,"result":{"terminals":[{"handle":"term_a","title":"ext-codex"}]}}`)
	failed := event("before", "term_a", `{"ok":true,"result":{"terminal":{"tail":["loading"]}}}`)
	if failed.Next != "failed" || failed.Reason != "not-agent" {
		t.Fatal(failed)
	}
	replayV5Startup(f)
	reply := f.send(zoneInput{Op: "peek"}, "outbox")
	f.send(zoneInput{Op: "ack", ID: reply["id"].(string)}, "ack")
	current := f.send(assistMessage("new", "@codex 继续观察"), "forward")["id"].(string)
	newEvent := assistCommand(current, "")
	newEvent.Assistant.Startup = "loading"
	start := f.send(newEvent, "assistant")
	if start["delay"] != 2 || start["next"] != "before" {
		t.Fatal(start)
	}
	f.restart()
	f.reject(newEvent)
	f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	ready := f.send(assistCommand(current, ""), "assistant")
	if !slices.Equal(ready["steps"].([]string), []string{"before", "idle", "send"}) {
		t.Fatal(ready)
	}
	f.restart()
}

func TestStartupObservations(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("observe"), "forward")["id"].(string)
	q := assistCommand(id, "")
	q.Assistant.Wait = "timeout"
	f.reject(q)
	q.Assistant.Wait = ""
	q.Assistant.Startup = "blocked"
	if got := f.send(q, "assistant"); got["reason"] != "blocked" || got["delay"] != 10 {
		t.Fatal(got)
	}
	f.reject(zoneInput{Op: "compute", Task: "自检", ID: id})
	f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
	f.send(assistCommand(id, ""), "assistant")
	f.reject(q)
	q = assistCommand(id, "")
	q.Assistant.Wait = "probe"
	v := f.send(q, "assistant")
	if !slices.Equal(v["steps"].([]string), []string{"wait", "probe"}) {
		t.Fatal(v)
	}
	f.restart()
	q = assistCommand(id, "")
	q.Assistant.Wait = "exited"
	if got := f.send(q, "assistant"); got["reason"] != "no-terminal" {
		t.Fatal(got)
	}
	f.restart()
	f.reject(q)
}

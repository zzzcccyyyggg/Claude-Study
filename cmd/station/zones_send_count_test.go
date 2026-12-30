package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

// The D5 heartbeat can legitimately lag the live queue until its next tick.
// Outside of an active loop bridge-status returns the initial live state.
func checkSendStatus(f *collectionFlow, want int) {
	f.t.Helper()
	before := len(f.z.history.Events)
	for _, op := range []string{"bridge-status-file", "bridge-status"} {
		if op == "bridge-status" && f.z.loop.status != nil {
			continue
		}
		if got := f.send(zoneInput{Op: op}, op)["sendq"]; got != want {
			f.t.Fatalf("%s sendq = %v, want %d", op, got, want)
		}
	}
	if len(f.z.history.Events) != before {
		f.t.Fatal("status read added a history event")
	}
}

func checkSendCount(f *collectionFlow, want int) {
	f.t.Helper()
	checkSendStatus(f, want)
	// A live /桥 appends its own delivery. Ask on a replay of this exact
	// boundary so that the next assertion can follow the original cursor.
	probe, err := replayConnectionHistory(f.t, f.z.history)
	if err != nil {
		f.t.Fatal(err)
	}
	checkCountReply(probe, want)
}

func checkCountReply(f *collectionFlow, want int) {
	f.t.Helper()
	msg := dispatchMsg(fmt.Sprintf("count-%d", len(f.z.history.Events)), "/桥")
	before := len(f.z.dispatch.notes)
	out := f.send(msg, "reply")
	if out["command"] != "bridge" || !strings.Contains(out["text"].(string), fmt.Sprintf("待发回 %d 条", want)) {
		f.t.Fatalf("want %d pending before /桥: %v", want, out)
	}
	if f.z.legacyV24 {
		if f.z.sendCount() != want || len(f.z.dispatch.notes) != before {
			f.t.Fatal("legacy /桥 created a pending reply")
		}
		return
	}
	if f.z.sendCount() != want+1 || len(f.z.dispatch.notes) != before+1 {
		f.t.Fatal("expected one new /桥 delivery")
	}
	added := f.z.dispatch.notes[before]
	if added.kind != "reply" || added.to != "主控" || added.text != out["text"] || added.presented || added.id == "" {
		f.t.Fatal("wrong queued /桥 response")
	}
	if want == 0 {
		confirmTextReply(f, out)
		f.reject(zoneInput{Op: "dispatch-peek"})
	}
}

func sendCountAnswer(f *collectionFlow) string {
	f.t.Helper()
	id := f.send(collectionMsg("long"), "forward")["id"].(string)
	answer := strings.Join([]string{
		strings.Repeat("核对第一份材料。", 120),
		strings.Repeat("核对第二份材料。", 120),
		strings.Repeat("请核对压缩包内容。", 120),
	}, "\n\n")
	f.send(zoneInput{Op: "act", ID: id, Answer: answer}, "completed")
	return id
}

func TestBridgeSendCountParts(t *testing.T) {
	f := collectionStart(t, false)
	first := sendCountAnswer(f)
	checkSendCount(f, 3)
	if f.z.turns[first].presented {
		t.Fatal("query presented a reply")
	}
	second := f.send(dispatchMsg("other", "@claude 简短答复"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: second, Answer: "已经核对。"}, "completed")
	checkSendCount(f, 4)
	peek := zoneInput{Op: "dispatch-peek"}
	item := f.send(peek, "outbox")
	parts := item["parts"].([]string)
	if len(parts) != 3 || item["request"] != first {
		t.Fatal("unexpected first reply")
	}
	expectDrain(f, deliveryObservation(item, 0, wxbridge.ChatEvidence{Title: "其他"}), "retry", false, 0)
	checkSendCount(f, 4)
	for i, text := range parts {
		expectDrain(f, deliveryObservation(item, i, deliveryTextSeen("主控", text)), "sent", i == 2, 1500)
		checkSendCount(f, 3-i)
		f.restart()
		checkSendCount(f, 3-i)
		f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
		next := f.send(peek, "outbox")
		if i < 2 && (next["id"] != item["id"] || next["index"] != i+1 || !slices.Equal(next["parts"].([]string), parts[i+1:])) {
			t.Fatal("count changed part order or cursor")
		}
		if i == 2 {
			if next["request"] != second {
				t.Fatal("wrong second reply")
			}
			f.send(zoneInput{Op: "ack", ID: next["id"].(string)}, "ack")
		}
	}
	checkSendCount(f, 0)
}

func TestBridgeSendCountInterrupted(t *testing.T) {
	f := collectionStart(t, false)
	unknown := f.send(dispatchMsg("u", "@claude 发送中的请求"), "forward")["id"].(string)
	dispatchFrame(f, unknown, "open", "list", "")
	fixed := f.send(collectionMsg("fixed"), "forward")["id"].(string)
	dispatchSend(f, fixed, false)
	for i := 2; i > 0; i-- {
		checkSendCount(f, i)
		n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if n["kind"] != "ack" {
			t.Fatal(n)
		}
		f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	}
	checkSendCount(f, 0)
	if len(f.z.queue.Pending()) != 2 {
		t.Fatal("pending work counted as finished")
	}
	restartUncertain(f, fixed)
	for i, want := range []string{fixed, unknown} {
		checkSendCount(f, 2-i)
		item := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
		if item["request"] != want {
			t.Fatal("wrong interrupted receipt")
		}
		f.send(zoneInput{Op: "ack", ID: item["id"].(string)}, "ack")
	}
	checkSendCount(f, 0)
}

func TestBridgeSendCountFiles(t *testing.T) {
	for _, auto := range []bool{false, true} {
		t.Run(fmt.Sprintf("auto=%t", auto), func(t *testing.T) {
			f := completedFlow(t, auto)
			parts := completedBatch(f, []string{"首件.txt", "末件.txt"}, []string{"待发甲", "待发乙"})
			checkSendCount(f, 2)
			f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
			checkSendCount(f, 2)
			for _, turn := range f.z.turns {
				if turn.presented || turn.decision != nil || turn.output == nil || len(f.z.offers) != 0 {
					t.Fatal("count triggered an output scan")
				}
			}
			peek := zoneInput{Op: "dispatch-peek"}
			first := f.send(peek, "outbox")
			checkSendCount(f, 4)
			f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
			f.reject(peek)
			checkSendCount(f, 4)
			f.send(zoneInput{Op: "file-link"}, "file-link")
			for i, p := range parts {
				expectDrain(f, deliveryObservation(first, i, deliveryTextSeen("主控", p)), "sent", false, 1500)
				checkSendCount(f, 3-i)
				f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
				if i == 0 {
					g := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
					checkSendCount(g, 3)
				}
			}
			f.restart()
			checkSendCount(f, 2)
			if auto {
				evidence := wxbridge.ChatEvidence{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}}}
				expectDrain(f, deliveryObservation(first, 2, evidence), "sent", true, 1500)
			} else {
				prompt := first["parts"].([]string)[2]
				expectDrain(f, deliveryObservation(first, 2, deliveryTextSeen("主控", prompt)), "sent", true, 1500)
			}
			checkSendCount(f, 1)
			last := f.send(peek, "notice")
			f.send(zoneInput{Op: "ack", ID: last["id"].(string)}, "ack")
			checkSendCount(f, 0)
			if !auto {
				if len(f.z.offers) != 2 {
					t.Fatal("waiting offers were consumed")
				}
				claim := f.send(dispatchMsg("claim", "/取 首件.txt"), "reply")
				checkSendCount(f, 1)
				f.restart()
				checkSendCount(f, 1)
				confirm := zoneInput{Op: "verify-delivery", ID: claim["receipt"].(string), Delivery: []wxbridge.ChatEvidence{{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}}}}}
				f.send(confirm, "ack")
				f.reject(confirm)
				checkSendCount(f, 0)
			}
		})
	}
}

func TestBridgeSendCountCachedStatus(t *testing.T) {
	f := collectionStart(t, false)
	sendCountAnswer(f)
	f.view("主控", "前文")
	q := zoneInput{Op: "bridge-status"}
	if got := f.send(q, q.Op)["sendq"]; got != 3 {
		t.Fatalf("heartbeat count: %v", got)
	}
	item := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	expectDrain(f, deliveryObservation(item, 0, deliveryTextSeen("主控", item["parts"].([]string)[0])), "sent", false, 1500)
	checkSendCount(f, 2)
	if got := f.send(q, q.Op)["sendq"]; got != 3 {
		t.Fatalf("status cache changed without a heartbeat: %v", got)
	}
	f.tick(bridgeTickInput{ElapsedMS: 10000})
	if got := f.send(q, q.Op)["sendq"]; got != 2 {
		t.Fatalf("heartbeat refresh: %v", got)
	}
}

func TestBridgeSendCountRevision(t *testing.T) {
	f := collectionStart(t, false)
	f.z.legacyV19 = true
	f.z.legacyV24 = true
	sendCountAnswer(f)
	checkSendStatus(f, 1)
	checkCountReply(f, 1)
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 19
	}
	n := len(f.z.history.Events)
	oldHash := f.z.history.Events[n-1].Result
	f.restart()
	if f.z.legacyV19 || f.z.legacyV24 {
		t.Fatal("replay mode leaked to a live session")
	}
	checkSendStatus(f, 3)
	checkCountReply(f, 3)
	f.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
	f.restart()
	events := f.z.history.Events
	if events[n-1].Result != oldHash || events[n-1].Revision != 19 || events[n].Revision != zoneRevision || events[n].Result == oldHash {
		t.Fatal("lost the old reply or the revision boundary")
	}
	events[n-1].Revision = 20
	if _, err := replayConnectionHistory(t, f.z.history); err == nil {
		t.Fatal("accepted a mismatched historical /桥 receipt")
	}
	events[n-1].Revision = 19
	events[n+1].Revision = 19
	if _, err := replayConnectionHistory(t, f.z.history); err == nil {
		t.Fatal("accepted revision downgrade after a current event")
	}
}

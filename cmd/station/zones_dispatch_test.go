package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"wscompute/orca"
	"wscompute/wxbridge"
)

func dispatchMsg(id, text string) zoneInput {
	q := collectionMsg(id)
	q.Message.Text = text
	return q
}

func dispatchFrame(f *collectionFlow, id, kind, next, payload string) orca.Transition {
	f.t.Helper()
	frame := &orca.Frame{Kind: kind}
	switch kind {
	case "open", "list", "create":
	default:
		frame.Handle = "term_demo"
	}
	if payload != "" {
		frame.Envelope = json.RawMessage(payload)
	}
	state := f.send(zoneInput{Op: "backend", ID: id, Backend: frame}, "backend")["state"].(orca.Transition)
	if state.Next != next {
		f.t.Fatalf("backend %s: %+v", kind, state)
	}
	return state
}
func dispatchSend(f *collectionFlow, id string, lost bool) {
	f.t.Helper()
	dispatchFrame(f, id, "open", "list", "")
	dispatchFrame(f, id, "list", "create", `{"ok":true,"result":{"terminals":[]}}`)
	dispatchFrame(f, id, "create", "before", `{"ok":true,"result":{"pane":{"handle":"term_demo"}}}`)
	dispatchFrame(f, id, "before", "idle", `{"ok":true,"result":{"terminal":{"source":"screen","tail":["› Ask Codex to do anything","90% context left"]}}}`)
	dispatchFrame(f, id, "idle", "send", `{"ok":true,"result":{"wait":{"satisfied":true,"status":"running"}}}`)
	if lost {
		dispatchFrame(f, id, "send", "open", `{"ok":false,"error":{"code":"connection_closed","data":{"orchestrationRequestId":"retry-me"}}}`)
		return
	}
	dispatchFrame(f, id, "send", "wait", `{"ok":true,"result":{"send":{"accepted":true,"prompt":{"stages":["turn_started"]}}}}`)
}

func TestDispatchStopRetainsAcceptedOrUncertain(t *testing.T) {
	for _, lost := range []bool{false, true} {
		f := collectionStart(t, false)
		id := f.send(collectionMsg("a"), "forward")["id"].(string)
		tail := f.send(collectionMsg("b"), "forward")["id"].(string)
		dispatchSend(f, id, lost)
		f.send(zoneInput{Op: "advance", Seconds: 120}, "flushed")
		phase := "等答复"
		if lost {
			phase = "发送中"
		}
		check := f.send(dispatchMsg("q", "/状态"), "reply")
		if check["pending"] != 2 || !strings.Contains(check["text"].(string), phase+"（2 分钟）") {
			t.Fatal(check)
		}
		stop := f.send(dispatchMsg("s", "/停"), "reply")
		if stop["discarded"] != 1 || stop["retained"] != 1 || stop["pending"] != 2 {
			t.Fatal(stop)
		}
		f.reject(zoneInput{Op: "act", ID: tail, Answer: "ambiguous"})
		f.restart()
		p, ok := f.z.queue.Progress(id)
		if !ok || lost && p.RetryID != "retry-me" || !lost && p.Phase != "sent" {
			t.Fatal(p)
		}
		f.reject(zoneInput{Op: "act", ID: id, Answer: "duplicate"})
		if lost {
			continue
		}
		dispatchFrame(f, id, "wait", "after", `{"ok":true,"result":{"wait":{"satisfied":true,"status":"running"}}}`)
		dispatchFrame(f, id, "after", "completed", `{"ok":true,"result":{"terminal":{"handle":"term_demo","source":"screen","tail":["› 确认任务","• 结果仍可交付。","─ Worked for 3s","› Ask Codex to do anything","90% context left"]}}}`)
		queued := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if queued["request"] != tail || queued["kind"] != "queued" {
			t.Fatal(queued)
		}
		f.send(zoneInput{Op: "ack", ID: queued["id"].(string)}, "ack")
		confirmTextReply(f, check)
		confirmTextReply(f, stop)
		out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
		if out["request"] != id || !strings.Contains(fmt.Sprint(out["parts"]), "结果仍可交付") {
			t.Fatal(out)
		}
		f.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
		f.send(zoneInput{Op: "advance", Seconds: 120}, "flushed")
		status := f.send(dispatchMsg("last", "/状态"), "reply")
		if !strings.Contains(status["text"].(string), "上次答复：2 分钟前") {
			t.Fatal(status)
		}
		f.restart()
		confirmTextReply(f, status)
		f.reject(zoneInput{Op: "dispatch-peek"})
	}
}

func TestDispatchInterleavedNotices(t *testing.T) {
	f := collectionStart(t, false)
	show := zoneInput{Op: "dispatch-peek"}
	one := f.send(collectionMsg("a"), "forward")["id"].(string)
	initial := f.send(show, "notice")
	old := zoneInput{Op: "ack", ID: initial["id"].(string)}
	f.send(collectionMsg("b"), "forward")
	other := f.send(dispatchMsg("c", "@claude 另一条"), "forward")
	f.send(zoneInput{Op: "act", ID: one, Answer: "答复"}, "completed")
	f.reject(old)
	notice := f.send(show, "notice")
	if notice["kind"] != "queued" || !strings.Contains(fmt.Sprint(notice["parts"]), "前面还有 1 条") {
		t.Fatal(notice)
	}
	f.restart()
	if !reflect.DeepEqual(notice, f.send(show, "notice")) {
		t.Fatal("lost notice")
	}
	f.send(zoneInput{Op: "ack", ID: notice["id"].(string)}, "ack")
	independent := f.send(show, "notice")
	if independent["request"] != other["id"] {
		t.Fatal("coalesced unrelated ack")
	}
	f.send(zoneInput{Op: "ack", ID: independent["id"].(string)}, "ack")
	reply := f.send(show, "outbox")
	if reply["request"] != one {
		t.Fatal(reply)
	}
	f.send(zoneInput{Op: "ack", ID: reply["id"].(string)}, "ack")
	f.reject(show)
	list := f.send(dispatchMsg("list", "/列表"), "reply")["text"].(string)
	if !strings.Contains(list, "* claude") || strings.Count(list, "队列 1 条") != 2 {
		t.Fatal(list)
	}
	for i := 0; i < 4; i++ {
		f.send(dispatchMsg(fmt.Sprint("p", i), "消息"), "forward")
	}
	limit := f.send(dispatchMsg("full", "超限"), "reply")
	if limit["reason"] != "queue_full" {
		t.Fatal(limit)
	}
	f.restart()
}

func TestDispatchGroupRoutingAndRevocation(t *testing.T) {
	f := collectionStart(t, false)
	ask := zoneInput{Op: "message", Message: &wxbridge.Event{Title: "项目组(3)", Side: "L", Sender: "张三", ID: "a", Text: "@助手 进度"}}
	id := f.send(ask, "forward")["id"].(string)
	peek := zoneInput{Op: "dispatch-peek"}
	start := f.send(peek, "notice")
	if start["to"] != "项目组" || start["parts"].([]string)[0] != "张三：已开始处理" {
		t.Fatal(start)
	}
	f.send(zoneInput{Op: "ack", ID: start["id"].(string)}, "ack")
	dispatchSend(f, id, false)
	f.send(zoneInput{Op: "advance", Seconds: 180}, "flushed")
	busy := `{"ok":true,"result":{"wait":{"satisfied":false,"status":"running"}}}`
	dispatchFrame(f, id, "wait", "wait", busy)
	dispatchFrame(f, id, "wait", "wait", busy)
	waiting := f.send(peek, "notice")
	if waiting["to"] != "主控" || waiting["kind"] != "waiting" || waiting["parts"].([]string)[0] != "[群「项目组」的 codex] 还在处理（已 3 分钟）" {
		t.Fatal(waiting)
	}
	f.send(zoneInput{Op: "ack", ID: waiting["id"].(string)}, "ack")
	f.reject(peek)
	blocked := `{"ok":true,"result":{"wait":{"blockedReason":"agent-approval-prompt","status":"running"}}}`
	dispatchFrame(f, id, "wait", "wait", blocked)
	f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
	dispatchFrame(f, id, "wait", "wait", blocked)
	n := f.send(peek, "notice")
	if n["to"] != "主控" || n["kind"] != "blocked" || len(f.z.dispatch.notes) != 1 {
		t.Fatal(n)
	}
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	f.reject(peek)
	f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
	f.send(controlRoster("主控", "李四"), "roster")
	f.reject(peek)
	f.restart()
	f.reject(zoneInput{Op: "ack", ID: n["id"].(string)})
	f.reject(peek)
}

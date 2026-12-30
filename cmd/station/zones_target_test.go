package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"wscompute/orca"
	"wscompute/proto"
	"wscompute/wxbridge"
)

func TestDispatchStopKeepsNoticeAndDeadline(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("busy"), "forward")["id"].(string)
	dispatchFrame(f, id, "open", "list", "")
	dispatchFrame(f, id, "list", "create", `{"ok":true,"result":{"terminals":[]}}`)
	dispatchFrame(f, id, "create", "before", `{"ok":true,"result":{"pane":{"handle":"term_demo"}}}`)
	dispatchFrame(f, id, "before", "idle", `{"ok":true,"result":{"terminal":{"source":"screen","tail":["› Ask Codex to do anything","90% context left"]}}}`)
	dispatchFrame(f, id, "idle", "open", `{"ok":true,"result":{"wait":{"satisfied":false,"status":"running"}}}`)
	show := zoneInput{Op: "dispatch-peek"}
	active := f.send(show, "notice")
	stop := f.send(dispatchMsg("stop", "/停"), "reply")
	f.reject(zoneInput{Op: "act", ID: id, Answer: "old"})
	if !reflect.DeepEqual(active, f.send(show, "notice")) {
		t.Fatal("lost presented item")
	}
	f.restart()
	got := f.send(dispatchMsg("status", "/状态"), "reply")
	if got["pending"] != 0 || !strings.Contains(got["text"].(string), "发送中") {
		t.Fatal(got)
	}
	next := f.send(collectionMsg("next"), "forward")["id"].(string)
	f.send(zoneInput{Op: "advance", Seconds: 9}, "flushed")
	f.reject(zoneInput{Op: "backend", ID: next, Backend: &orca.Frame{Kind: "open"}})
	f.reject(zoneInput{Op: "act", ID: next, Answer: "too soon"})
	for _, kind := range []string{"ack", "retry"} {
		n := f.send(show, "notice")
		if n["kind"] != kind || n["request"] != id {
			t.Fatal(n)
		}
		f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	}
	confirmTextReply(f, stop)
	confirmTextReply(f, got)
	f.reject(show)
	f.restart()
	f.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
	f.send(zoneInput{Op: "act", ID: next, Answer: "accepted"}, "completed")
	f.confirm(f.send(show, "outbox"))
}

func TestStationTransferReportSurvivesReplay(t *testing.T) {
	f := collectionStart(t, false)
	msg := zoneInput{Op: "message", Message: &wxbridge.Event{ID: "asset", Title: "主控", Side: "L", Attachment: &wxbridge.Attachment{Name: "说明.txt", Data: []byte("local fixture")}}}
	f.send(msg, "buffer")
	f.send(dispatchMsg("caption", "@codex 打包"), "buffer")
	r := f.send(zoneInput{Op: "advance", Seconds: 4}, "flushed")["items"].([]row)
	act := zoneInput{Op: "act", ID: r[0]["id"].(string), Task: "ZIP打包"}
	f.send(act, "completed")
	status := func() row { return f.panel("GET", "/ws01/compute", "", 200)["data"].(row) }
	before := status()
	x, ok := before["lastXfer"].(proto.XferStat)
	job := f.z.history.Events[len(f.z.history.Events)-1].Outcome.Job
	if !ok || x.Kind != "get" || x.Bytes != int64(len(job.File.Data)) || x.Ms < 1 || x.At == "" || before["version"] != "offline-station" {
		t.Fatal(before)
	}
	if strings.Contains(fmt.Sprint(before), "说明.txt") {
		t.Fatal("panel exposed file name")
	}
	f.restart()
	f.reject(act)
	if len(f.z.slots) != 0 || !reflect.DeepEqual(before, status()) {
		t.Fatal("replayed task or lost report")
	}
	f.panel("POST", "/ws01/compute/disconnect", `{"slot":1}`, 200)
	if status()["lastXfer"] != nil {
		t.Fatal("slot reused last transfer")
	}
}

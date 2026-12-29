package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
	"wscompute/xfer"
)

func sweepDay(f *collectionFlow) {
	f.t.Helper()
	for range 24 {
		f.send(zoneInput{Op: "advance", Seconds: 3600}, "flushed")
	}
}

func sweepRequest(mode string, days int) zoneInput {
	return zoneInput{Op: "xfer-sweep", Mode: mode, Days: days}
}

func checkSweep(f *collectionFlow, mode string, days, want int) {
	f.t.Helper()
	got := f.send(sweepRequest(mode, days), "xfer-sweep")
	if got["removed"] != want || got["mode"] != mode || got["comm"] != f.z.comm || got["work"] != f.z.work {
		f.t.Fatal(got)
	}
}

func TestXferSweepInbound(t *testing.T) {
	for _, disk := range []bool{false, true} {
		f := collectionStart(t, false)
		f.z.processes = disk
		for _, q := range []zoneInput{sweepRequest("startup", 2), sweepRequest("in", 0), sweepRequest("in", -1), sweepRequest("in", 3651), sweepRequest("unknown", 1), sweepRequest("recover-staged", 0), {Op: "status", Days: 1}, {Op: "xfer-sweep", Mode: "in", ID: "ws01", Days: 1}} {
			f.reject(q)
		}
		checkSweep(f, "in", 3650, 0)
		name := "收件.txt"
		f.send(inboundMsg("first", name, "demo", 0), "buffer")
		if !f.z.wechat.HasStagedBatch() {
			t.Fatal("lost batch marker")
		}
		f.reject(sweepRequest("in", 1))
		f.send(dispatchMsg("prompt", "@codex 核对收件"), "buffer")
		rows := f.inFlush(4)
		if len(rows) != 1 || rows[0]["uploaded"] != 1 || f.z.wechat.HasStagedBatch() {
			t.Fatal(rows)
		}
		id := rows[0]["id"].(string)
		for range 23 {
			f.inFlush(3600)
		}
		f.inFlush(3596)
		checkSweep(f, "in", 1, 0)
		f.inFlush(1)
		f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
		f.reject(sweepRequest("in", 1))
		f.reject(sweepRequest("startup", 0))
		f.send(zoneInput{Op: "file-link"}, "file-link")
		checkSweep(f, "startup", 0, 0)
		checkSweep(f, "in", 2, 0)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e := f.z.event(ctx, sweepRequest("in", 1)); !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		checkSweep(f, "in", 1, 1)
		checkSweep(f, "in", 1, 0)
		if _, e := f.z.inbox.Input(name); e != xfer.ErrNotFound {
			t.Fatal(e)
		}
		if got := f.z.turns[id].inputs; len(got) != 1 || string(got[0].Data) != "demo" {
			t.Fatal("active input lost")
		}
		f.restart()
		if _, e := f.z.inbox.Input(name); e != xfer.ErrNotFound {
			t.Fatal(e)
		}
		f.send(zoneInput{Op: "act", ID: id, Task: "文件校验"}, "completed")
		if got := f.send(zoneInput{Op: "peek"}, "outbox"); !strings.Contains(got["parts"].([]string)[0], "4 字节") {
			t.Fatal(got)
		}
		f.send(inboundMsg("new", name, "other", 0), "buffer")
		if got, e := f.z.inbox.Input(name); e != nil || string(got) != "other" {
			t.Fatal(got, e)
		}
	}
}

func TestXferSweepOfflineInterval(t *testing.T) {
	f := collectionStart(t, false)
	f.send(directoryPut("成果.txt", "report"), "workspace-output")
	scanOutputs(f, 2)
	f.send(inboundMsg("open", "收件.txt", "input", 0), "buffer")
	f.send(zoneInput{Op: "advance", Mode: "offline", Days: 2}, "advanced")
	f.restart()
	if !f.z.hasStaleStage() || !f.z.wechat.HasStagedBatch() {
		t.Fatal("idle interval consumed staged inputs or outputs")
	}
	f.reject(sweepRequest("in", 1))
	checkSweep(f, "startup", 0, 1)
	rows := f.inFlush(1)
	if len(rows) != 1 || rows[0]["uploaded"] != 1 {
		t.Fatal(rows)
	}
	checkSweep(f, "in", 1, 1)
	f.restart()
}

func TestXferSweepExplicitAndHistory(t *testing.T) {
	f := collectionStart(t, false)
	name := "成果.txt"
	f.send(directoryPut(name, "v1"), "workspace-output")
	scanOutputs(f, 2)
	peek := zoneInput{Op: "dispatch-peek"}
	first := f.send(peek, "notice")
	sweepDay(f)
	checkSweep(f, "startup", 0, 0)
	f.inFlush(1)
	if !f.z.hasStaleStage() {
		t.Fatal("no expiry")
	}
	f.restart()
	got := f.send(peek, "notice")
	if got["id"] != first["id"] || string(got["attachment"].(*labFile).Data) != "v1" {
		t.Fatal(got)
	}
	f.reject(sweepRequest("recover-staged", 0))
	checkSweep(f, "startup", 0, 1)
	checkSweep(f, "startup", 0, 0)
	f.reject(zoneInput{Op: "ack", ID: first["id"].(string)})
	f.reject(zoneInput{Op: "drain", ID: first["id"].(string), Mode: "missing"})
	f.restart()
	outputState(f, name, "failed")
	problem := deliveryIssue(f, "/取 "+name)
	if problem["id"] == first["id"] || f.z.hasStaleStage() {
		t.Fatal(problem)
	}
	f.send(zoneInput{Op: "ack", ID: problem["id"].(string)}, "ack")
	out := f.send(dispatchMsg("again", "/取 "+name), "reply")
	if string(out["attachment"].(*labFile).Data) != "v1" {
		t.Fatal(out)
	}
	f.restart()
}

func TestXferSweepStoredColdStart(t *testing.T) {
	f := newInflightFixture(t)
	name := "跨日.txt"
	f.send(directoryPut(name, "v1"), "workspace-output")
	scanOutputs(f.collectionFlow, 2)
	sweepDay(f.collectionFlow)
	f.reopen(true)
	if f.z.hasStaleStage() {
		t.Fatal("removed at 24h")
	}
	f.send(directoryPut(name, "v2"), "workspace-output")
	scanOutputs(f.collectionFlow, 2)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	n := len(f.z.history.Events)
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 6
	}
	f.reopen(true)
	for range 2 {
		if len(f.z.history.Events) != n+1 || f.z.history.Events[n].Request.Mode != "recover-staged" || f.z.hasStaleStage() {
			t.Fatal("cold restart repeated or omitted")
		}
		f.reject(zoneInput{Op: "dispatch-peek"})
		f.reopen(false)
	}
	f.send(zoneInput{Op: "file-link"}, "file-link")
	outputState(f.collectionFlow, name, "queued")
	file := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if string(file["attachment"].(*labFile).Data) != "v2" {
		t.Fatal(file)
	}
	f.send(zoneInput{Op: "ack", ID: file["id"].(string)}, "ack")
	outputState(f.collectionFlow, name, "sent")
	problem := deliveryIssue(f.collectionFlow, name)
	f.send(zoneInput{Op: "ack", ID: problem["id"].(string)}, "ack")
	f.reopen(true)
	f.verifyNoNotice()
}

func TestXferSweepDistinctAllocations(t *testing.T) {
	f := collectionStart(t, true)
	for _, p := range []struct{ work, comm, label string }{{"ws01", "ws02", "A"}, {"ws03", "ws04", "B"}} {
		f.create(`{"name":"工作`+p.label+`"}`, p.work)
		f.create(`{"name":"通讯`+p.label+`","role":"comm","target":"`+p.work+`"}`, p.comm)
		f.send(zoneInput{Op: "file-link"}, "file-link")
		f.send(directoryPut("相同.txt", p.label), "workspace-output")
		scanOutputs(f, 2)
		if len(f.z.dispatch.notes) != 1 || f.z.dispatch.notes[0].attachment == nil {
			t.Fatal("no pending media", p)
		}
		if p.label == "A" {
			f.panel("POST", "/ws02/stop", "", 200)
		}
	}
	sweepDay(f)
	f.inFlush(1)
	if !f.z.hasStaleStage() {
		t.Fatal("expected expiry")
	}
	h := f.z.history
	original := h.Events
	h.Events = make([]zoneRecord, historyCount)
	if e := f.z.recoverStaged(t.Context()); !errors.Is(e, errHistoryCapacity) || !f.z.hasStaleStage() {
		t.Fatal(e)
	}
	h.Events = original
	n := len(h.Events)
	if e := f.z.recoverStaged(t.Context()); e != nil || len(h.Events) != n+1 || f.z.comm != "ws04" {
		t.Fatal(e)
	}
	f.restart()
	for _, key := range []string{"ws02", "ws04"} {
		r := f.z.routes[key]
		if len(r.dispatch.notes) != 1 || r.dispatch.notes[0].attachment != nil || r.dispatch.notes[0].kind != "delivery-issue" || r.outputs.entries["相同.txt"].state != "failed" {
			t.Fatal(key)
		}
	}
}

func TestXferSweepPartialText(t *testing.T) {
	for _, sent := range []int{0, 1, 2} {
		f := collectionStart(t, false)
		id := f.send(collectionMsg("turn"), "forward")["id"].(string)
		f.send(zoneInput{Op: "act", ID: id, Answer: strings.Repeat("段落", 900)}, "completed")
		turn := f.z.turns[id]
		// Publish a local plain-text station artifact through the same verified
		// transport as a fixed task. No external tool or station is required.
		if e := f.z.publish(turn, &labFile{Name: "工作结果.txt", Data: []byte("demo")}); e != nil {
			t.Fatal(e)
		}
		f.inFlush(4)
		peek := zoneInput{Op: "dispatch-peek"}
		first := f.send(peek, "outbox")
		parts := first["parts"].([]string)
		if len(parts) != 2 || first["attachment"] == nil || turn.stagedAt.IsZero() {
			t.Fatal("missing staged file")
		}
		for index := range sent {
			expectDrain(f, deliveryObservation(first, index, deliveryTextSeen("主控", parts[index])), "sent", false, 1500)
			f.inFlush(2)
		}
		f.z.now = f.z.now.Add(24*time.Hour + time.Second)
		checkSweep(f, "startup", 0, 1)
		if sent < len(parts) {
			next := f.send(peek, "outbox")
			if !slices.Equal(next["parts"].([]string), parts[sent:]) || next["attachment"] != nil || next["file"].(wxbridge.FileDecision).Reason != "missing" {
				t.Fatal("lost text or resent media")
			}
			for i := sent; i < len(parts); i++ {
				expectDrain(f, deliveryObservation(first, i, deliveryTextSeen("主控", parts[i])), "sent", i == len(parts)-1, 1500)
				f.inFlush(2)
			}
		}
		if len(f.z.turns) != 0 {
			t.Fatal("dropped media left a stuck cursor")
		}
		f.reject(zoneInput{Op: "ack", ID: first["id"].(string)})
		deliveryIssue(f, "暂存已过期")
		checkSweep(f, "startup", 0, 0)
	}
}

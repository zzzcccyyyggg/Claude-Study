package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"wscompute/station"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

func directoryOp(action string) zoneInput {
	return zoneInput{Op: "workspace-output", Output: &outputInput{Action: action}}
}
func directoryPut(name, text string) zoneInput {
	q := directoryOp("put")
	q.Output.Name = name
	q.Output.Data = []byte(text)
	return q
}
func simulateFault(f *collectionFlow, fault string) {
	q := directoryOp("fault")
	q.Output.Fault = fault
	f.send(q, "workspace-output")
}
func scanOutputs(f *collectionFlow, n int) {
	f.t.Helper()
	for range n {
		f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
	}
}
func outputState(f *collectionFlow, name, want string) {
	f.t.Helper()
	rows := f.send(directoryOp("list"), "workspace-output")["items"].([]row)
	for _, r := range rows {
		if r["name"] == name && r["state"] == want {
			return
		}
	}
	f.t.Fatalf("expected %q %q in %v", name, want, rows)
}

func TestOutputBaselineAndVersions(t *testing.T) {
	f := collectionStart(t, false)
	seed := directoryPut("归档.txt", "archived")
	seed.Output.Action = "seed"
	f.send(seed, "workspace-output")
	const name = "季度.txt"
	put := directoryPut(name, "first")
	f.send(put, "workspace-output")
	f.reject(put)
	f.reject(seed)
	peek := zoneInput{Op: "dispatch-peek"}
	scanOutputs(f, 1)
	f.reject(peek)
	f.restart()
	scanOutputs(f, 1)
	first := f.send(peek, "notice")
	file := first["attachment"].(*labFile)
	if string(file.Data) != "first" || file.Name != name {
		t.Fatal(first)
	}
	file.Data[0] = 'x'
	f.send(directoryPut(name, "second"), "workspace-output")
	held := f.send(peek, "notice")
	if string(held["attachment"].(*labFile).Data) != "first" {
		t.Fatal(held)
	}
	f.send(zoneInput{Op: "ack", ID: first["id"].(string)}, "ack")
	outputState(f, name, "pending")
	scanOutputs(f, 2)
	second := f.send(peek, "notice")
	if string(second["attachment"].(*labFile).Data) != "second" || second["id"] == first["id"] {
		t.Fatal(second)
	}
	f.send(zoneInput{Op: "ack", ID: second["id"].(string)}, "ack")
	outputState(f, name, "sent")
	f.send(directoryPut(name, "second"), "workspace-output")
	scanOutputs(f, 2)
	f.reject(peek)
	outputState(f, name, "duplicate")
	outputState(f, "归档.txt", "baseline")
	got := f.send(dispatchMsg("manual", "/取 归档"), "reply")
	if string(got["attachment"].(*labFile).Data) != "archived" {
		t.Fatal(got)
	}
	f.restart()
}

func TestOutputFaultRetryAndManual(t *testing.T) {
	f := collectionStart(t, false)
	const name = "重试.txt"
	f.send(directoryPut(name, "retry"), "workspace-output")
	simulateFault(f, "list")
	scanOutputs(f, 2)
	f.restart()
	v := f.send(directoryOp("list"), "workspace-output")
	if v["failures"] != 2 || v["next_seconds"] != 30 {
		t.Fatal(v)
	}
	simulateFault(f, "fetch")
	scanOutputs(f, 4)
	outputState(f, name, "retry")
	f.restart()
	scanOutputs(f, 2)
	outputState(f, name, "failed")
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["file"].(wxbridge.FileDecision).Status != "failed" || n["attachment"] != nil {
		t.Fatal(n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	simulateFault(f, "")
	scanOutputs(f, 2)
	f.reject(zoneInput{Op: "dispatch-peek"})
	r := f.send(dispatchMsg("retry", "/取 重试"), "reply")
	if string(r["attachment"].(*labFile).Data) != "retry" {
		t.Fatal(r)
	}
	f.restart()
}

func TestOutputPauseAndRevoke(t *testing.T) {
	f := collectionStart(t, false)
	const name = "暂停.txt"
	f.send(directoryPut(name, "check"), "workspace-output")
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	scanOutputs(f, 5)
	f.send(zoneInput{Op: "link"}, "linked")
	outputState(f, name, "pending")
	scanOutputs(f, 2)
	peek := zoneInput{Op: "dispatch-peek"}
	receipt := f.send(peek, "notice")["id"].(string)
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(peek)
	f.reject(zoneInput{Op: "ack", ID: receipt})
	request := f.send(collectionMsg("during"), "forward")
	start := f.send(peek, "notice")
	if start["kind"] != "ack" {
		t.Fatal(start)
	}
	f.send(zoneInput{Op: "ack", ID: start["id"].(string)}, "ack")
	f.send(zoneInput{Op: "act", ID: request["id"].(string), Answer: "done"}, "completed")
	r := f.send(peek, "outbox")
	f.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
	f.restart()
	f.send(zoneInput{Op: "file-link"}, "file-link")
	if next := f.send(peek, "notice"); next["id"] != receipt {
		t.Fatal(next)
	}
	f.send(controlRoster("另一位"), "roster")
	f.send(controlRoster("主控"), "roster")
	f.restart()
	f.reject(peek)
	f.reject(zoneInput{Op: "ack", ID: receipt})
	outputState(f, name, "revoked")
	if r := f.send(dispatchMsg("withdrawn", "/取"), "reply"); strings.Contains(r["text"].(string), name) {
		t.Fatal(r)
	}
}

func TestOutputInactiveAndIsolation(t *testing.T) {
	z := newZoneHost(workspace.NewWithLimits(workspace.Limits{MaxShared: 2}))
	t.Cleanup(z.close)
	z.now = time.Unix(1700000000, 0).UTC()
	f := &collectionFlow{t, z}
	f.create(`{"name":"共享工作"}`, "ws01")
	f.create(`{"name":"甲通讯","role":"comm","target":"ws01"}`, "ws02")
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.send(directoryPut("a.txt", "hello"), "workspace-output")
	f.create(`{"name":"乙通讯","role":"comm","target":"ws01"}`, "ws03")
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.send(zoneInput{Op: "roster", Roster: json.RawMessage(`{"contacts":[{"name":"主控"},{"name":"乙方"}]}`)}, "roster")
	f.send(directoryPut("b.txt", "world"), "workspace-output")
	scanOutputs(f, 2)
	f.reject(zoneInput{Op: "dispatch-peek"})
	outputState(f, "b.txt", "unclaimed")
	f.send(controlRoster("主控"), "roster")
	if r := f.send(dispatchMsg("who", "/取"), "reply"); strings.Contains(r["text"].(string), ".txt") {
		t.Fatal(r)
	}
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	scanOutputs(f, 2)
	got := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if got["attachment"].(*labFile).Name != "a.txt" {
		t.Fatal(got)
	}
}

func TestOutputGuards(t *testing.T) {
	f := collectionStart(t, false)
	for _, bad := range []zoneInput{
		directoryPut("../a.txt", "sample"), directoryPut("id_rsa", "sample"), directoryPut("doc.txt", strings.Repeat("x", station.InlineBytes+1)),
		directoryPut("sample.txt", "密码为合成示例"), directoryOp("unknown"),
		{Op: "status", Output: &outputInput{Action: "list"}}, {Op: "workspace-output", Output: &outputInput{Action: "list"}, ID: "other"},
	} {
		f.reject(bad)
		if browserEvent(bad) {
			t.Fatal("browser accepted bad fixture")
		}
	}
	if f.z.outputs != nil || len(f.z.history.Events) != 0 {
		t.Fatal("rejected fixture retained")
	}
	if !sensitiveEvent(directoryPut("sample.txt", "密码为合成示例")) {
		t.Fatal("missed attachment")
	}
	if !browserEvent(directoryPut("示例报告.txt", "report-00000000-0000-4000-8000-000000000000")) || browserEvent(directoryPut("示例报告.txt", "report-invented")) {
		t.Fatal("sample gate")
	}
	f.z.offers = append(f.z.offers, zoneOffer{work: f.z.work, peer: "主控", file: wxbridge.Attachment{Name: "fixed.txt", Data: []byte("station")}, at: f.z.now})
	simulateFault(f, "list")
	r := f.send(dispatchMsg("exact", "/取 fixed.txt"), "reply")
	if string(r["attachment"].(*labFile).Data) != "station" {
		t.Fatal(r)
	}
}

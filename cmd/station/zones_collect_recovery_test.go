package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"wscompute/orca"
)

func collectStatus(f *collectionFlow, sent row) row {
	f.t.Helper()
	n := len(f.z.history.Events)
	for _, old := range f.send(zoneInput{Op: "assistant-status"}, "assistant-status")["items"].([]row) {
		if _, found := old["handle"]; found {
			f.t.Fatal("handle changed legacy status")
		}
	}
	f.reject(zoneInput{Op: "assistant-status", Mode: "unknown"})
	f.reject(zoneInput{Op: "assistant", Mode: "collect", Assistant: &assistantInput{}})
	items := f.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)
	if len(f.z.history.Events) != n {
		f.t.Fatal("query appended an event")
	}
	for _, item := range items {
		if item["id"] == sent["id"] && item["thread"] == sent["thread"] &&
			item["next"] == "wait" && item["handle"] == sent["handle"] {
			return item
		}
	}
	f.t.Fatal("could not recover the outstanding terminal", items)
	return nil
}

func TestBridgeCollectProcessReplay(t *testing.T) {
	f := collectionStart(t, false)
	f.z.processes = true
	f.send(assistMessage("question", "请核对结果"), "forward")
	sent := tickSent(f)
	if f.z.assistantHost.stats.Sends != 1 {
		t.Fatal("missing submission")
	}
	peek := zoneInput{Op: "dispatch-peek"}
	ack := f.send(peek, "notice")
	f.send(zoneInput{Op: "ack", ID: ack["id"].(string)}, "ack")
	lost := observedTurn(sent, "wait", "unreachable")
	first := checkCollected(t, tickCollected(f, 1000, lost), sent, "wait", "wait", "probe")
	if first["delay"] != 10 {
		t.Fatal(first)
	}

	restart := func() {
		blob := f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte)
		f.z.close()
		ctx := context.WithValue(t.Context(), stationProcesses{}, true)
		z, err := restoreZones(ctx, blob)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(z.close)
		f.z = z
		if z.assistantHost != nil || len(z.slots) != 0 {
			t.Fatal("replay started workers")
		}
	}
	restart()
	pending := collectStatus(f, sent)
	answer := observedTurn(pending, "answer", "仅取回一次")
	if pending["delay"] != 10 || len(tickCollected(f, 9999, answer)) != 0 || f.z.assistantHost != nil {
		t.Fatal("premature worker call", pending)
	}
	restart()
	checkCollected(t, tickCollected(f, 1, answer), sent, "completed", "wait", "after")
	h := f.z.assistantHost
	if h == nil || h.stats != (orca.TerminalStats{Calls: 2, Recovered: 1}) || len(h.receipts) != 0 {
		t.Fatal("expected one reconnection without sending")
	}
	restart()
	if len(tickCollected(f, 1000, answer)) != 0 || f.z.assistantHost != nil {
		t.Fatal("duplicate resumed old work")
	}
	for _, want := range []struct{ action, kind, part string }{
		{"notice", "retry", "连上以后自动把答复取回来"},
		{"outbox", "", "仅取回一次"},
		{"notice", "reconnected", "又连上工作区了"},
	} {
		message := f.send(peek, want.action)
		if message["to"] != "主控" || message["request"] != sent["id"] ||
			want.kind != "" && message["kind"] != want.kind || !strings.Contains(strings.Join(message["parts"].([]string), ""), want.part) {
			t.Fatal(message)
		}
		f.send(zoneInput{Op: "ack", ID: message["id"].(string)}, "ack")
	}
	restart()
	f.reject(peek)
}

func TestBridgeCollectInterruptedIntake(t *testing.T) {
	f := newInflightFixture(t)
	f.send(controlRoster("主控"), "roster")
	f.view("主控", "已有")
	f.send(assistMessage("current", "待回复"), "forward")
	sent := tickSent(f.collectionFlow)
	f.reopen(true)
	answer := observedTurn(sent, "answer", "先前的回复")
	q := tickObservation(t, row{"dispatch": true, "elapsed_ms": 1200, "collect": []row{answer}})
	q.Tick.Screen = loopView("主控", "已有", "同一轮的新请求")
	got := f.send(q, "bridge-tick")
	checkCollected(t, got["assistants"].([]row), sent, "completed", "wait", "after")
	if m := f.stored().Incoming; m == nil || m.Tick == nil {
		t.Fatal("expected durable intake marker")
	}
	// The response was computed but the tick never committed. Only the
	// intake prefix is recovered. No terminal observation may run early.
	f.reopen(false)
	collectStatus(f.collectionFlow, sent)
	if _, ok := f.z.queue.PendingReply(sent["id"].(string)); ok {
		t.Fatal("consumed uncommitted answer")
	}
	checkCollected(t, tickCollected(f.collectionFlow, 0, answer), sent, "completed", "wait", "after")
	f.reopen(true)
	if _, ok := f.z.queue.PendingReply(sent["id"].(string)); !ok {
		t.Fatal("committed answer lost")
	}
	if rows := tickCollected(f.collectionFlow, 10, answer); len(rows) > 0 {
		t.Fatal(rows)
	}
}

func TestBridgeCollectNativeSent(t *testing.T) {
	f := collectionStart(t, false)
	f.send(assistMessage("native", "跨目录等待"), "forward")
	sent := tickSent(f)
	tree, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	rows := g.send(zoneInput{Op: "assistant-status", Mode: "collect"}, "assistant-status")["items"].([]row)
	if len(rows) != 1 || rows[0]["next"] != "wait" || rows[0]["handle"] != sent["handle"] ||
		rows[0]["thread"] != sent["thread"] || g.z.assistantHost != nil {
		t.Fatal(rows)
	}
	v := rows[0]
	reply := observedTurn(v, "answer", "迁移回来")
	reply["origin"] = v["origin"]
	checkCollected(t, tickCollected(g, 1200, reply), v, "completed", "wait", "after")
	if g.z.assistantHost.stats.Sends != 0 || g.z.assistantHost.stats.Recovered != 1 {
		t.Fatal(g.z.assistantHost.stats)
	}
	out := g.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if out["request"] != v["id"] || !strings.Contains(out["parts"].([]string)[0], "迁移回来") {
		t.Fatal(out)
	}
}

func TestBridgeCollectEmptyClockRestored(t *testing.T) {
	f := collectionStart(t, false)
	f.send(assistMessage("clock", "等待空画面"), "forward")
	sent := tickSent(f)
	empty := observedTurn(sent, "wait", "empty")
	// A delayed first observation must not count the previous idle minute.
	a := checkCollected(t, tickCollected(f, 60000, empty), sent, "wait", "wait", "after")
	if a["delay"] != 3 {
		t.Fatal(a)
	}
	f.restart()
	if early := tickCollected(f, 2999, empty); len(early) > 0 {
		t.Fatal(early)
	}
	checkCollected(t, tickCollected(f, 24001, empty), sent, "wait", "wait", "after")
	f.restart()
	if collectStatus(f, sent)["delay"] != 3 {
		t.Fatal("lost read delay")
	}
	checkCollected(t, tickCollected(f, 3000, empty), sent, "completed", "wait", "after")
	f.restart()
	out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if !slices.Equal(out["parts"].([]string), []string{"[claude] （没有可读的答复）"}) {
		t.Fatal(out)
	}
}

func TestBridgeCollectReusedHandleAfterImport(t *testing.T) {
	f := collectionStart(t, false)
	f.send(assistMessage("prior", "较早请求"), "forward")
	first := tickSent(f)
	checkCollected(t, tickCollected(f, 1000, observedTurn(first, "answer", "首次答复")), first, "completed", "wait", "after")
	out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	f.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
	f.send(assistMessage("later", "下一轮请求"), "forward")
	second := tickSent(f)
	if first["handle"] != second["handle"] || first["id"] == second["id"] {
		t.Fatal(first, second)
	}
	tree, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	g := nativeStoreFlow(t, nativeFresh(t, tree))
	status := zoneInput{Op: "assistant-status", Mode: "collect"}
	current := g.send(status, "assistant-status")["items"].([]row)[0]
	for _, k := range []string{"id", "thread", "handle"} {
		if current[k] != first[k] {
			t.Fatal("test must reproduce the old identity", current, first)
		}
	}
	stale := observedTurn(first, "answer", "上轮迟到的消息")
	if rows := tickCollected(g, 1000, stale); len(rows) > 0 || g.z.assistantHost != nil {
		t.Fatal("completed a different request using stale observation", rows)
	}
	origin, ok := current["origin"].(string)
	if !ok || origin == "" {
		t.Fatal("missing cold-import identity", current)
	}
	stale["origin"] = "different-import"
	if rows := tickCollected(g, 1000, stale); len(rows) > 0 || g.z.assistantHost != nil {
		t.Fatal("foreign origin accepted")
	}
	valid := observedTurn(current, "answer", "这一轮的新答复")
	valid["origin"] = origin
	g.restart()
	checkCollected(t, tickCollected(g, 1, valid), current, "completed", "wait", "after")
	g.restart()
	reply := g.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if !strings.Contains(reply["parts"].([]string)[0], "这一轮的新答复") {
		t.Fatal(reply)
	}
}

func TestBridgeCollectSeparateColdImports(t *testing.T) {
	for _, kind := range []string{"bridge", "host"} {
		t.Run(kind, func(t *testing.T) {
			base := collectionStart(t, false)
			tree, err := base.z.nativeSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			load := func(id string) (*collectionFlow, row) {
				var f *collectionFlow
				if kind == "bridge" {
					f = nativeStoreFlow(t, nativeFresh(t, tree))
				} else {
					f = hostCycle(t, base, false)
				}
				f.send(assistMessage(id, "处理相同名称的文件"), "forward")
				head := tickSent(f)
				f.restart()
				return f, collectStatus(f, head)
			}
			_, a := load("first-copy")
			g, b := load("second-copy")
			for _, key := range []string{"id", "thread", "handle"} {
				if a[key] != b[key] {
					t.Fatalf("need matching %s for this test", key)
				}
			}
			cross := observedTurn(a, "answer", "甲区结果")
			cross["origin"] = a["origin"]
			if rows := tickCollected(g, 1000, cross); len(rows) > 0 {
				t.Fatal("accepted another import's result", rows)
			}
			if a["origin"] == nil || b["origin"] == nil || a["origin"] == b["origin"] {
				t.Fatal("no distinct import IDs")
			}
			// Full backups retain the precise pending request.
			h := hostCycle(t, g, true)
			if collectStatus(h, b)["origin"] != b["origin"] {
				t.Fatal("backup lost the import ID")
			}
			valid := observedTurn(b, "answer", "乙区结果")
			valid["origin"] = b["origin"]
			checkCollected(t, tickCollected(h, 1000, valid), b, "completed", "wait", "after")
			h.restart()
			out := h.send(zoneInput{Op: "dispatch-peek"}, "outbox")
			if !strings.Contains(out["parts"].([]string)[0], "乙区结果") {
				t.Fatal(out)
			}
		})
	}
}

func TestBridgeCollectLegacyImportReplay(t *testing.T) {
	base := collectionStart(t, false)
	tree, err := base.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"bridge", "host"} {
		t.Run(kind, func(t *testing.T) {
			var f *collectionFlow
			var id *string
			if kind == "bridge" {
				f = nativeStoreFlow(t, nativeFresh(t, tree))
				id = &f.z.history.Bridge.ImportID
			} else {
				f = hostCycle(t, base, false)
				id = &f.z.history.Host.ImportID
			}
			for _, bad := range []string{"broken", strings.Repeat("z", 32), strings.Repeat("A", 32)} {
				*id = bad
				cp, err := f.z.history.checkpoint()
				if err != nil {
					t.Fatal(err)
				}
				if z, e := restoreZones(t.Context(), cp["snapshot"].([]byte)); e == nil {
					z.close()
					t.Fatal("malformed identity restored")
				}
			}
			// 026530c stored only files. Its history must still accept the
			// matching original observation, including on a second replay.
			*id = ""
			f.restart()
			if f.z.collectSource != digestFile(nativeJSON(tree)) && kind == "bridge" {
				t.Fatal("legacy input digest changed")
			}
			f.send(assistMessage("legacy", "处理上次的文档"), "forward")
			head := collectStatus(f, tickSent(f))
			seen := observedTurn(head, "answer", "上次的结果")
			seen["origin"] = head["origin"]
			f.restart()
			checkCollected(t, tickCollected(f, 1000, seen), head, "completed", "wait", "after")
			f.restart()
			out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
			if !strings.Contains(out["parts"].([]string)[0], "上次的结果") {
				t.Fatal(out)
			}
		})
	}
}

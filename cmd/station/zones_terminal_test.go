package main

import (
	"strings"
	"testing"
)

func terminalQuery(f *collectionFlow, id, text, mode string) row {
	f.t.Helper()
	q := assistMessage(id, text)
	q.Mode = mode
	return f.send(q, "reply")
}

func TestTerminalCommands(t *testing.T) {
	f := collectionStart(t, false)
	check := func(id, mode, expected string) {
		t.Helper()
		r := terminalQuery(f, id, "/列表", mode)
		if s := r["text"].(string); !strings.Contains(s, expected) || strings.Contains(s, "term_") {
			t.Fatal(r)
		}
	}
	check("initial", "", "* claude：未运行，队列 0 条")
	if r := terminalQuery(f, "no-pane", "/停", ""); !strings.Contains(r["text"].(string), "中断没发出去") {
		t.Fatal(r)
	}
	job := f.send(assistMessage("head", "请核对"), "forward")
	if job["session"] != "session-000000000001" {
		t.Fatal("query allocated a session", job)
	}
	id := job["id"].(string)
	check("initial-queue", "", "* claude：未运行，队列 1 条")
	start := f.send(assistCommand(id, ""), "assistant")
	if start["next"] != "wait" {
		t.Fatal(start)
	}
	tail := f.send(assistMessage("tail", "等待中"), "forward")
	check("queued", "", "* claude：忙，队列 2 条")
	check("probe", "probe-failed", "* claude：不知道（后端不可用），队列 2 条")
	blocked := terminalQuery(f, "failed", "/停", "interrupt-failed")
	if blocked["retained"] != 1 || blocked["discarded"] != 1 || !strings.Contains(blocked["text"].(string), "中断没发出去") {
		t.Fatal(blocked)
	}
	f.reject(assistCommand(tail["id"].(string), "不能提交"))
	f.restart()
	check("after", "", "* claude：忙，队列 1 条")
	stopped := terminalQuery(f, "succeeded", "/停", "")
	if stopped["text"] != "[claude] 已发中断，清掉了排队的 0 条" || stopped["retained"] != 1 {
		t.Fatal(stopped)
	}
	done := f.send(assistCommand(id, "仍可收到结果"), "assistant")
	if done["handle"] != start["handle"] || done["next"] != "completed" {
		t.Fatal(done)
	}
	check("after-answer", "", "* claude：空闲，队列 0 条")
	f.restart()
	check("restored", "", "* claude：空闲，队列 0 条")
	terminalQuery(f, "model", "/模型 test high", "close-failed")
	check("not-adopted", "", "* claude：未运行，队列 0 条")
	if s := terminalQuery(f, "stale", "/停", ""); !strings.Contains(s["text"].(string), "中断没发出去") {
		t.Fatal(s)
	}
	f.restart()
}

func TestTerminalGroupIsolation(t *testing.T) {
	f := collectionStart(t, false)
	group := f.send(inflightGroupInput(), "forward")
	id := group["id"].(string)
	f.send(assistCommand(id, ""), "assistant")
	terminalQuery(f, "select", "@codex", "")
	own := terminalQuery(f, "own", "/停", "")
	if !strings.Contains(own["text"].(string), "中断没发出去") {
		t.Fatal(own)
	}
	g := terminalQuery(f, "group", "/停 项目组", "")
	if g["text"] != "群「项目组」：[codex] 已发中断，清掉了排队的 0 条" || g["retained"] != 1 {
		t.Fatal(g)
	}
	f.send(controlRoster("主控"), "roster")
	f.reject(assistCommand(id, "旧成员"))
	f.send(controlRoster("主控", "张三"), "roster")
	f.restart()
	g = terminalQuery(f, "again", "/停 项目组", "")
	if !strings.Contains(g["text"].(string), "中断没发出去") {
		t.Fatal(g)
	}
}

func TestTerminalCommandOrdersBufferedFiles(t *testing.T) {
	f := collectionStart(t, false)
	f.send(inboundMsg("file", "示例.txt", "synthetic", 0), "buffer")
	out := terminalQuery(f, "stop", "/停", "interrupt-failed")
	prior, _ := out["before"].([]row)
	if len(prior) != 1 || prior[0]["action"] != "forward" || prior[0]["uploaded"] != 1 ||
		out["discarded"] != 1 || out["retained"] != 0 || !strings.Contains(out["text"].(string), "中断没发出去") {
		t.Fatal(out)
	}
	f.restart()
	f.reject(assistCommand(prior[0]["id"].(string), "不能重投"))
	if after := f.inFlush(11); len(after) != 0 {
		t.Fatal(after)
	}
}

func TestTerminalManualAndLegacy(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("manual"), "forward")["id"].(string)
	dispatchSend(f, id, false)
	// Emulate a v4 event and preserve its exact failure wording during replay.
	f.z.legacyWorkflow = true
	v := terminalQuery(f, "legacy", "/停", "")
	if !strings.Contains(v["text"].(string), "中断没发出去") {
		t.Fatal(v)
	}
	records := f.z.history.Events
	for i := range records {
		records[i].Revision = 4
	}
	f.z.legacyWorkflow = false
	f.restart()
	if s := terminalQuery(f, "live", "/停", ""); !strings.Contains(s["text"].(string), "已发中断") {
		t.Fatal(s)
	}
	dispatchFrame(f, id, "wait", "probe", `{"ok":false,"error":{"code":"connection_closed"}}`)
	if s := terminalQuery(f, "offline", "/列表", ""); !strings.Contains(s["text"].(string), "* codex：不知道（后端不可用）") {
		t.Fatal(s)
	}
	if s := terminalQuery(f, "disconnected", "/停", ""); !strings.Contains(s["text"].(string), "中断没发出去") {
		t.Fatal(s)
	}
	dispatchFrame(f, id, "probe", "wait", `{"ok":true,"result":{"terminal":{"handle":"term_demo","source":"screen","tail":["90% context left"]}}}`)
	if s := terminalQuery(f, "online", "/列表", ""); !strings.Contains(s["text"].(string), "* codex：忙") {
		t.Fatal(s)
	}
	dispatchFrame(f, id, "wait", "failed", `{"ok":false,"error":{"code":"terminal_exited"}}`)
	if s := terminalQuery(f, "dead", "/停", ""); !strings.Contains(s["text"].(string), "中断没发出去") {
		t.Fatal(s)
	}
	f.restart()
}

func TestTerminalStopKeepsStationReceipt(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(assistMessage("start", "执行合成自检"), "forward")["id"].(string)
	f.send(assistCommand(id, ""), "assistant")
	req := zoneInput{Op: "compute", ID: id, Task: "自检", Mode: "background"}
	job := f.send(req, "submitted")["job"].(string)
	f.send(assistMessage("queued", "等待处理"), "forward")
	f.reject(assistCommand(id, "过早的答复"))
	stop := terminalQuery(f, "stop", "/停", "")
	if stop["retained"] != 1 || stop["discarded"] != 1 || !strings.Contains(stop["text"].(string), "已发中断") {
		t.Fatal(stop)
	}
	f.reject(req)
	f.reject(assistCommand(id, "不应在领取前提交"))
	wait := zoneInput{Op: "wait", ID: job}
	if done := f.send(wait, "completed"); done["id"] != id || done["job"] != job {
		t.Fatal(done)
	}
	f.reject(wait)
	if ans := f.send(zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}}, "assistant"); ans["next"] != "completed" {
		t.Fatal(ans)
	}
	f.restart()
}

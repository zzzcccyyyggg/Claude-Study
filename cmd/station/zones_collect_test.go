package main

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/station"
	"wscompute/workspace"
)

// Use the flattened JSON event accepted by the station. The identifier,
// thread and handle must all come from the same submission.
func observedTurn(sent row, field string, value any) row {
	return row{"id": sent["id"], "handle": sent["handle"], "thread": sent["thread"], field: value}
}

func tickObservation(t *testing.T, tick row) zoneInput {
	t.Helper()
	raw, err := json.Marshal(row{"op": "bridge-tick", "tick": tick})
	if err != nil {
		t.Fatal(err)
	}
	var q zoneInput
	if err = station.DecodeStrict(raw, &q); err != nil {
		t.Fatal(err)
	}
	return q
}

func tickCollected(f *collectionFlow, elapsed int, observations ...row) []row {
	f.t.Helper()
	tick := row{"dispatch": true, "elapsed_ms": elapsed}
	if len(observations) > 0 {
		tick["collect"] = observations
	}
	out := f.send(tickObservation(f.t, tick), "bridge-tick")
	items, ok := out["assistants"].([]row)
	if !ok || items == nil {
		f.t.Fatal("expected an array of assistant transitions", out)
	}
	return items
}

func tickSent(f *collectionFlow) row {
	f.t.Helper()
	items := tickCollected(f, 0)
	if len(items) != 1 || items[0]["next"] != "wait" || !slices.Contains(items[0]["steps"].([]string), "send") {
		f.t.Fatal("missing initial submission", items)
	}
	return items[0]
}

func checkCollected(t *testing.T, items []row, sent row, next string, steps ...string) row {
	t.Helper()
	if len(items) != 1 || items[0]["id"] != sent["id"] || items[0]["handle"] != sent["handle"] || items[0]["thread"] != sent["thread"] ||
		items[0]["next"] != next || !slices.Equal(items[0]["steps"].([]string), steps) {
		t.Fatal("unexpected collection", items)
	}
	return items[0]
}

func TestBridgeCollectFrozenHeads(t *testing.T) {
	f := collectionStart(t, false)
	first := f.send(collectionMsg("direct-a"), "forward")["id"].(string)
	next := f.send(collectionMsg("direct-b"), "forward")["id"].(string)
	group := f.send(inflightGroupInput(), "forward")["id"].(string)
	start := tickCollected(f, 0)
	if len(start) != 2 || start[0]["id"] != first || start[1]["id"] != group || start[0]["handle"] == start[1]["handle"] {
		t.Fatal(start)
	}
	a, b := start[0], start[1]
	// The caller supplies observations in reverse order. Even a correct
	// guess at the shared terminal cannot collect or send the second turn.
	late := observedTurn(a, "answer", "不能提前完成")
	late["id"] = next
	rows := tickCollected(f, 1000, observedTurn(b, "busy", true), late, observedTurn(a, "answer", "甲的合成答复"))
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	byID := map[any]row{}
	for _, r := range rows {
		byID[r["id"]] = r
	}
	checkCollected(t, []row{byID[first]}, a, "completed", "wait", "after")
	checkCollected(t, []row{byID[group]}, b, "wait", "wait")
	if p, ok := f.z.queue.Progress(next); !ok || p.Phase != "queued" {
		t.Fatal("second turn submitted in same tick", p)
	}
	if p, ok := f.z.queue.Progress(group); !ok || p.Phase != "sent" {
		t.Fatal(p)
	}
	reply, ok := f.z.queue.PendingReply(first)
	if !ok || !strings.Contains(reply.Text, "甲的合成答复") {
		t.Fatal(reply)
	}
	// A delayed observation cannot consume the new head, even when
	// the new turn reuses the previous terminal.
	subsequent := tickSent(f)
	if subsequent["id"] != next || subsequent["handle"] != a["handle"] {
		t.Fatal(subsequent)
	}
	if rows = tickCollected(f, 1000, observedTurn(a, "answer", "重复结果")); len(rows) != 0 {
		t.Fatal(rows)
	}
	checkCollected(t, tickCollected(f, 1000, observedTurn(subsequent, "answer", "第二轮")), subsequent, "completed", "wait", "after")
	checkCollected(t, tickCollected(f, 1000, observedTurn(b, "answer", "乙的合成答复")), b, "completed", "wait", "after")
	for id, text := range map[string]string{next: "第二轮", group: "乙的合成答复"} {
		if reply, ok := f.z.queue.PendingReply(id); !ok || !strings.Contains(reply.Text, text) {
			t.Fatal(id, reply)
		}
	}
}

func TestBridgeCollectRejectBeforeAdvancing(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("strict"), "forward")["id"].(string)
	sent := tickSent(f)
	valid := observedTurn(sent, "answer", "这条有效观察也不能被消费")
	before, serial, count := f.z.now, f.z.loop.serial, len(f.z.history.Events)
	reject := func(dispatch bool, items ...row) {
		t.Helper()
		if items == nil {
			items = []row{}
		}
		raw, err := json.Marshal(row{"op": "bridge-tick", "tick": row{"dispatch": dispatch, "collect": items, "elapsed_ms": 12000}})
		if err != nil {
			t.Fatal(err)
		}
		var q zoneInput
		if station.DecodeStrict(raw, &q) == nil {
			f.reject(q)
		}
		if !f.z.now.Equal(before) || f.z.loop.serial != serial || len(f.z.history.Events) != count {
			t.Fatal("invalid observation advanced the clock", items)
		}
		if p, ok := f.z.queue.Progress(id); !ok || p.Phase != "sent" {
			t.Fatal("valid prefix was applied", p)
		}
	}
	reject(false)
	reject(false, valid)
	reject(true)
	reject(true, valid, observedTurn(sent, "busy", true))
	for _, key := range []string{"id", "thread", "handle"} {
		bad := maps.Clone(valid)
		delete(bad, key)
		reject(true, bad)
		for _, value := range []string{"", " prefix", "suffix ", "in\nternal"} {
			bad[key] = value
			reject(true, bad)
		}
	}
	// Give every malformed entry its own ID. A decoder that validates
	// only observations matching an active request would mishandle these.
	for _, fields := range []row{
		{}, {"answer": ""}, {"answer": "  "}, {"busy": false}, {"use_result": false}, {"wait": "unknown"}, {"blocked": "bad reason"},
		{"answer": "x", "busy": true}, {"answer": "x", "use_result": true}, {"blocked": "agent-update-prompt", "wait": "timeout"},
		{"use_result": true, "busy": true}, {"startup": "loading"}, {"answer": "x", "other": true}, {"busy": "yes"},
	} {
		bad := row{"id": "missing", "thread": "other", "handle": "term_other"}
		maps.Copy(bad, fields)
		reject(true, valid, bad)
	}
	checkCollected(t, tickCollected(f, 1000, valid), sent, "completed", "wait", "after")
}

func TestBridgeCollectStaleAndManualBackend(t *testing.T) {
	f := collectionStart(t, false)
	queued := f.send(collectionMsg("stale"), "forward")
	id := queued["id"].(string)
	early := row{"id": id, "thread": queued["thread"], "handle": "term_old", "answer": "尚未提交"}
	if rows := tickCollected(f, 0, early); len(rows) != 0 || !f.z.queue.Ready(id) {
		t.Fatal("collection must never double as submission", rows)
	}
	sent := tickSent(f)
	for _, key := range []string{"id", "thread", "handle"} {
		bad := observedTurn(sent, "answer", "过期结果")
		bad[key] = "different"
		if rows := tickCollected(f, 0, bad); len(rows) != 0 {
			t.Fatal(key, rows)
		}
	}
	checkCollected(t, tickCollected(f, 0, observedTurn(sent, "answer", "当前回合")), sent, "completed", "wait", "after")
	if rows := tickCollected(f, 0, observedTurn(sent, "answer", "不能改答复")); len(rows) != 0 {
		t.Fatal(rows)
	}
	if reply, ok := f.z.queue.PendingReply(id); !ok || !strings.Contains(reply.Text, "当前回合") {
		t.Fatal(reply)
	}

	g := collectionStart(t, false)
	msg := g.send(collectionMsg("manual"), "forward")
	request := msg["id"].(string)
	dispatchSend(g, request, false)
	manual := row{"id": request, "thread": msg["thread"], "handle": "term_demo", "answer": "禁止接管"}
	if rows := tickCollected(g, 1000, manual); len(rows) != 0 {
		t.Fatal(rows)
	}
	if p, ok := g.z.queue.Progress(request); !ok || p.Phase != "sent" {
		t.Fatal(p)
	}
	dispatchFrame(g, request, "wait", "after", `{"ok":true,"result":{"wait":{"satisfied":true}}}`)
}

func TestBridgeCollectWaitingAndBackoff(t *testing.T) {
	for _, tc := range []struct {
		name, field, value, next string
		delay                    int
		steps                    []string
	}{
		{"timeout", "wait", "timeout", "wait", 0, []string{"wait"}},
		{"probe", "wait", "probe", "wait", 0, []string{"wait", "probe"}},
		{"unreachable", "wait", "unreachable", "wait", 10, []string{"wait", "probe"}},
		{"exited", "wait", "exited", "failed", 0, []string{"wait"}},
		{"empty", "wait", "empty", "wait", 3, []string{"wait", "after"}},
		{"blocked", "blocked", "agent-approval-prompt", "wait", 10, []string{"wait"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collectionStart(t, false)
			id := f.send(collectionMsg("wait"), "forward")["id"].(string)
			sent := tickSent(f)
			got := checkCollected(t, tickCollected(f, 1000, observedTurn(sent, tc.field, tc.value)), sent, tc.next, tc.steps...)
			answer := observedTurn(sent, "answer", "等待结束")
			if tc.next == "failed" {
				if got["reason"] != "no-terminal" {
					t.Fatal(got)
				}
				if rows := tickCollected(f, 0, answer); len(rows) != 0 {
					t.Fatal(rows)
				}
				return
			}
			if tc.delay > 0 {
				if got["delay"] != tc.delay || got["can_compute"] != false {
					t.Fatal(got)
				}
				if early := tickCollected(f, tc.delay*1000-1, answer); len(early) != 0 {
					t.Fatal(early)
				}
			}
			if p, ok := f.z.queue.Progress(id); !ok || p.Phase != "sent" {
				t.Fatal(p)
			}
			checkCollected(t, tickCollected(f, 1, answer), sent, "completed", "wait", "after")
		})
	}
}

func TestBridgeCollectPermissionGates(t *testing.T) {
	for _, mode := range []string{"manual", "diagnostic", "unlink", "member", "file"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			switch mode {
			case "member":
				f.send(inflightGroupInput(), "forward")
			case "file":
				f.send(inboundMsg("doc", "样本.txt", "合成文本", 0), "buffer")
				f.send(dispatchMsg("caption", "@codex 查看附件"), "buffer")
				if batch := f.inFlush(4); len(batch) != 1 || batch[0]["uploaded"] != 1 {
					t.Fatal(batch)
				}
			default:
				f.send(collectionMsg("first"), "forward")
			}
			sent := tickSent(f)
			id := sent["id"].(string)
			answer := observedTurn(sent, "answer", "恢复后才可读取")
			switch mode {
			case "manual":
				f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
			case "diagnostic":
				f.send(diagnosticEvent("hold", false), "yield")
			case "unlink":
				f.send(zoneInput{Op: "unlink"}, "unlinked")
			case "member":
				f.send(controlRoster("主控", "李四"), "roster")
			case "file":
				f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
			}
			blocked := f.send(tickObservation(t, row{"dispatch": true, "collect": []row{answer}}), "bridge-tick")
			if got, _ := blocked["assistants"].([]row); len(got) != 0 {
				t.Fatal("advanced without permission", got)
			}
			if _, ok := f.z.queue.PendingReply(id); ok {
				t.Fatal("answer leaked")
			}
			if mode == "member" {
				f.send(controlRoster("主控", "张三"), "roster")
				if got := tickCollected(f, 0, answer); len(got) != 0 {
					t.Fatal("revived old answer", got)
				}
				return
			}
			if p, ok := f.z.queue.Progress(id); !ok || p.Phase != "sent" {
				t.Fatal("lost pending request", p)
			}
			switch mode {
			case "manual":
				f.send(zoneInput{Op: "mode", Mode: "auto", Sequence: 2}, "mode")
			case "diagnostic":
				f.send(diagnosticEvent("release", false), "yield")
			case "unlink":
				f.send(zoneInput{Op: "link"}, "linked")
				if recheck := f.tick(bridgeTickInput{ElapsedMS: 30000}); recheck["result"] != "reload" {
					t.Fatal(recheck)
				}
			case "file":
				f.send(zoneInput{Op: "file-link"}, "file-link")
			}
			checkCollected(t, tickCollected(f, 0, answer), sent, "completed", "wait", "after")
		})
	}
}

func TestBridgeCollectSharedWorkspace(t *testing.T) {
	z := newZoneHost(workspace.NewWithLimits(workspace.Limits{MaxShared: 2}))
	t.Cleanup(z.close)
	z.now = time.Unix(1700000000, 0).UTC()
	f := &collectionFlow{t, z}
	f.create(`{"name":"共享工作"}`, "ws01")
	start := func(label, comm string) row {
		f.create(`{"name":"`+label+`","role":"comm","target":"ws01"}`, comm)
		f.send(collectionMsg("same-message"), "forward")
		return tickSent(f)
	}
	a := start("甲通讯", "ws02")
	b := start("乙通讯", "ws03")
	if a["id"] == b["id"] || a["thread"] != b["thread"] {
		t.Fatal("expected the same chat in separate allocations", a, b)
	}
	answerA, answerB := observedTurn(a, "answer", "甲的答复"), observedTurn(b, "answer", "乙的答复")
	if items := tickCollected(f, 1000, answerA); len(items) != 0 {
		t.Fatal("wrong allocation collected", items)
	}
	checkCollected(t, tickCollected(f, 1000, answerA, answerB), b, "completed", "wait", "after")
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	checkCollected(t, tickCollected(f, 1000, answerA, answerB), a, "completed", "wait", "after")
	for _, tc := range []struct {
		comm string
		sent row
		text string
	}{{"ws02", a, "甲的答复"}, {"ws03", b, "乙的答复"}} {
		q := z.routes[tc.comm].queue
		r, ok := q.Peek()
		if !ok || r.RequestID != tc.sent["id"] || !strings.Contains(r.Text, tc.text) {
			t.Fatal(tc.comm, r)
		}
	}
}

func TestBridgeCollectStationResult(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("fixed-task"), "forward")["id"].(string)
	sent := tickSent(f)
	use := observedTurn(sent, "use_result", true)
	if rows := tickCollected(f, 1000, use); len(rows) != 0 {
		t.Fatal("no result yet", rows)
	}
	job := f.send(zoneInput{Op: "compute", ID: id, Task: "自检", Mode: "background"}, "submitted")["job"].(string)
	for _, observation := range []row{use, observedTurn(sent, "answer", "抢先答复")} {
		if rows := tickCollected(f, 0, observation); len(rows) != 0 {
			t.Fatal("unclaimed station job", rows)
		}
	}
	result := f.send(zoneInput{Op: "wait", ID: job}, "completed")
	mismatch := maps.Clone(use)
	mismatch["thread"] = "其他会话"
	if rows := tickCollected(f, 0, mismatch); len(rows) != 0 {
		t.Fatal("used result on wrong thread", rows)
	}
	checkCollected(t, tickCollected(f, 1000, use), sent, "completed", "wait", "after")
	reply, ok := f.z.queue.PendingReply(id)
	if !ok || !strings.Contains(reply.Text, result["result"].(string)) {
		t.Fatal(reply, result)
	}
	if rows := tickCollected(f, 1000, use); len(rows) != 0 {
		t.Fatal("station result consumed twice", rows)
	}
	f.reject(zoneInput{Op: "wait", ID: job})
}

func TestBridgeCollectGroupNotices(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(inflightGroupInput(), "forward")["id"].(string)
	sent := tickSent(f)
	peek := zoneInput{Op: "dispatch-peek"}
	notice := func(kind, recipient string) string {
		t.Helper()
		n := f.send(peek, "notice")
		if n["request"] != id || n["kind"] != kind || n["to"] != recipient {
			t.Fatal(n)
		}
		f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
		return strings.Join(n["parts"].([]string), "")
	}
	notice("ack", "项目组")
	checkCollected(t, tickCollected(f, 180000, observedTurn(sent, "busy", true)), sent, "wait", "wait")
	notice("waiting", "主控")
	blocked := observedTurn(sent, "blocked", "agent-approval-prompt")
	checkCollected(t, tickCollected(f, 0, blocked), sent, "wait", "wait")
	if text := notice("blocked", "主控"); !strings.Contains(text, "/停 项目组") {
		t.Fatal(text)
	}
	checkCollected(t, tickCollected(f, 10000, blocked), sent, "wait", "wait")
	f.reject(peek)
	checkCollected(t, tickCollected(f, 10000, observedTurn(sent, "wait", "exited")), sent, "failed", "wait")
	group := f.send(peek, "outbox")
	text := strings.Join(group["parts"].([]string), "")
	if group["to"] != "项目组" || group["request"] != id || !strings.Contains(text, "管理员") || strings.Contains(text, "终端") || strings.Contains(text, "请检查示例") {
		t.Fatal("group received private diagnostics", group)
	}
	f.send(zoneInput{Op: "ack", ID: group["id"].(string)}, "ack")
	if text := notice("warning", "主控"); !strings.Contains(text, "终端") {
		t.Fatal(text)
	}
	f.reject(peek)
}

func TestBridgeCollectReconnectOrdering(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("retry"), "forward")["id"].(string)
	sent := tickSent(f)
	peek := zoneInput{Op: "dispatch-peek"}
	ack := func(kind string) {
		t.Helper()
		got := f.send(peek, "notice")
		if got["kind"] != kind || got["request"] != id || got["to"] != "主控" {
			t.Fatal(got)
		}
		f.send(zoneInput{Op: "ack", ID: got["id"].(string)}, "ack")
	}
	ack("ack")
	unreachable := observedTurn(sent, "wait", "unreachable")
	for i, delay := range []int{10, 30} {
		step := checkCollected(t, tickCollected(f, 1, unreachable), sent, "wait", "wait", "probe")
		if step["delay"] != delay || step["reason"] != "unreachable" {
			t.Fatal(step)
		}
		if i == 0 {
			ack("retry")
		}
		f.reject(peek)
		if early := tickCollected(f, delay*1000-1, unreachable); len(early) != 0 {
			t.Fatal(early)
		}
	}
	checkCollected(t, tickCollected(f, 1, observedTurn(sent, "answer", "重连取得原结果")), sent, "completed", "wait", "after")
	reply := f.send(peek, "outbox")
	if reply["request"] != id || !strings.Contains(strings.Join(reply["parts"].([]string), ""), "重连取得原结果") {
		t.Fatal(reply)
	}
	f.send(zoneInput{Op: "ack", ID: reply["id"].(string)}, "ack")
	ack("reconnected")
	f.reject(peek)
}

func TestBridgeCollectEmptyScreenClock(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("empty"), "forward")
	sent := tickSent(f)
	empty := observedTurn(sent, "wait", "empty")
	// Time spent waiting before the first collection is not a failed
	// read. The 30 second empty-result grace begins with that observation.
	for _, elapsed := range []int{90000, 27000} {
		out := checkCollected(t, tickCollected(f, elapsed, empty), sent, "wait", "wait", "after")
		if out["delay"] != 3 {
			t.Fatal(out)
		}
	}
	checkCollected(t, tickCollected(f, 3000, empty), sent, "completed", "wait", "after")
}

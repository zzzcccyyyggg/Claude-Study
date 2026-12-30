package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func dispatchCompareRead(f *collectionFlow, action, to, text string) row {
	f.t.Helper()
	r := f.send(zoneInput{Op: "dispatch-peek"}, action)
	if r["to"] != to || !slices.Equal(r["parts"].([]string), []string{text}) {
		f.t.Fatal("incorrect recipient or text", r)
	}
	f.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
	return r
}

func dispatchCompareReject(f *collectionFlow, id string) {
	f.t.Helper()
	dispatchFrame(f, id, "open", "list", "")
	dispatchFrame(f, id, "list", "create", `{"ok":true,"result":{"terminals":[]}}`)
	dispatchFrame(f, id, "create", "before", `{"ok":true,"result":{"pane":{"handle":"term_demo"}}}`)
	dispatchFrame(f, id, "before", "idle", `{"ok":true,"result":{"terminal":{"source":"screen","tail":["› Ask Codex to do anything","90% context left"]}}}`)
	dispatchFrame(f, id, "idle", "send", `{"ok":true,"result":{"wait":{"satisfied":true,"status":"running"}}}`)
	if next := dispatchFrame(f, id, "send", "failed", `{"ok":true,"result":{"send":{"accepted":false}}}`); next.Reason != "rejected" {
		f.t.Fatal(next)
	}
}

func TestDispatchCompareRejectedSubmit(t *testing.T) {
	f := collectionStart(t, false)
	first := f.send(collectionMsg("first"), "forward")["id"].(string)
	next := f.send(collectionMsg("next"), "forward")["id"].(string)
	dispatchCompareReject(f, first)
	if p := f.z.queue.Pending(); len(p) != 1 || p[0].ID != next || p[0].Position != 1 {
		t.Fatal(p)
	}
	f.restart()
	if x := dispatchCompareRead(f, "notice", "主控", "[codex] 已开始处理"); x["request"] != first {
		t.Fatal(x)
	}
	dispatchCompareRead(f, "notice", "主控", "[codex] 排队中，前面还有 1 条")
	dispatchCompareRead(f, "outbox", "主控", "[codex] 没发出去：智能体的终端没有接收这条输入。「确认任务」")
	f.reject(assistCommand(first, "重复"))
	f.send(zoneInput{Op: "act", ID: next, Answer: "第二条完成"}, "completed")
	dispatchCompareRead(f, "outbox", "主控", "[codex] 第二条完成")
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestDispatchCompareGroupSubmission(t *testing.T) {
	f := collectionStart(t, false)
	request := f.send(inflightGroupInput(), "forward")
	id := request["id"].(string)
	dispatchFrame(f, id, "open", "list", "")
	dispatchFrame(f, id, "list", "create", `{"ok":true,"result":{"terminals":[]}}`)
	next := dispatchFrame(f, id, "create", "failed", `{"ok":false,"error":{"code":"rejected"}}`)
	if next.Reason != "launch-failed" {
		t.Fatal(next)
	}
	f.restart()
	dispatchCompareRead(f, "notice", "项目组", "张三：已开始处理")
	dispatchCompareRead(f, "outbox", "项目组", "张三：这条没交给智能体（出了问题，已经告诉管理员）")
	gist := wxbridge.InflightGist(request["body"].(string))
	dispatchCompareRead(f, "notice", "主控", "[群「项目组」的 codex] 没发出去：没能在目标工作区里启动智能体。「"+gist+"」")
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestDispatchCompareCollectExit(t *testing.T) {
	for _, mode := range []string{"assistant", "backend", "bridge-tick"} {
		t.Run(mode, func(t *testing.T) {
			f := collectionStart(t, false)
			request := f.send(inflightGroupInput(), "forward")
			id := request["id"].(string)
			switch mode {
			case "assistant":
				f.send(assistCommand(id, ""), "assistant")
				q := assistCommand(id, "")
				q.Assistant.Wait = "exited"
				f.send(q, "assistant")
			case "backend":
				dispatchSend(f, id, false)
				dispatchFrame(f, id, "wait", "failed", `{"ok":true,"result":{"wait":{"status":"exited"}}}`)
			default:
				sent := tickSent(f)
				if items := tickCollected(f, 100, observedTurn(sent, "wait", "exited")); len(items) != 1 || items[0]["reason"] != "no-terminal" {
					t.Fatal(items)
				}
			}
			f.restart()
			dispatchCompareRead(f, "outbox", "项目组", "张三：这条的答复没取到（已经告诉管理员）")
			gist := wxbridge.InflightGist(request["body"].(string))
			dispatchCompareRead(f, "notice", "主控", "[群「项目组」的 codex] 取不到答复：找不到智能体的终端（没在运行，或者终端标题变了）。「"+gist+"」")
			f.reject(zoneInput{Op: "dispatch-peek"})
		})
	}
}

func TestDispatchCompareWaitingRecovery(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("wait"), "forward")["id"].(string)
	f.send(assistCommand(id, ""), "assistant")
	dispatchCompareRead(f, "notice", "主控", "[codex] 已开始处理")
	q := assistCommand(id, "")
	q.Assistant.Blocked = "agent-trust-workspace"
	f.send(q, "assistant")
	dispatchCompareRead(f, "notice", "主控", "[codex] 智能体停住了：在问要不要信任这个目录。要你在 Orca 里它的终端上处理，或者发 /停 打断；处理完以后答复会自动发回来")
	f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
	q = assistCommand(id, "")
	q.Assistant.Wait = "unreachable"
	f.send(q, "assistant")
	dispatchCompareRead(f, "notice", "主控", "[codex] "+unreachableText+"，智能体那边照样在做，连上以后自动把答复取回来，不用重发")
	f.restart()
	f.reject(assistCommand(id, "提前"))
	f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
	if got := f.send(assistCommand(id, "收到了"), "assistant"); !slices.Equal(got["steps"].([]string), []string{"wait", "after"}) {
		t.Fatal(got)
	}
	f.restart()
	dispatchCompareRead(f, "outbox", "主控", "[codex] 收到了")
	dispatchCompareRead(f, "notice", "主控", "[codex] 又连上工作区了")
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestDispatchCompareHistory(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(collectionMsg("old"), "forward")["id"].(string)
	f.z.legacyDispatch = true
	dispatchCompareReject(f, id)
	snapshot := func() []byte { return f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte) }
	old := snapshot()
	if bytes.Contains(old, []byte("DispatchDetail")) {
		t.Fatal("old dispatch acquired a detail marker")
	}
	f.restart()
	if !bytes.Equal(old, snapshot()) || f.z.legacyDispatch {
		t.Fatal("legacy history rewritten or legacy mode leaked")
	}
	dispatchCompareRead(f, "outbox", "主控", "[codex] 本次请求未能完成（rejected）。")
	id = f.send(assistMessage("new", "@claude 新一条"), "forward")["id"].(string)
	dispatchFrame(f, id, "open", "list", "")
	dispatchFrame(f, id, "list", "failed", `{"ok":false,"error":{"code":"terminal_not_found"}}`)
	if bytes.Count(snapshot(), []byte("DispatchDetail")) != 1 {
		t.Fatal("only the new failure should be marked")
	}
	f.restart()
	dispatchCompareRead(f, "notice", "主控", "[claude] 已开始处理")
	dispatchCompareRead(f, "outbox", "主控", "[claude] 没发出去：找不到智能体的终端（没在运行，或者终端标题变了）。「新一条」")
	f.restart()
	if f.z.usedDispatchDetail || f.z.legacyDispatch {
		t.Fatal("replay marker leaked")
	}
	f.z.history.Events[0].DispatchDetail = true
	if restored, err := restoreZones(t.Context(), snapshot()); err == nil {
		restored.close()
		t.Fatal("accepted an unrelated marker")
	}
}

func TestDispatchCompareSafeGist(t *testing.T) {
	for _, question := range []string{"演示\x1c文字\n  一二三四五六七八九十甲乙丙丁戊己庚辛", "测试 token=synthetic-private-phrase", "只显示前面\u202e伪造"} {
		speaker, admin := wxbridge.DispatchFailure("rejected", question, false, true)
		if speaker != "这条没交给智能体（出了问题，已经告诉管理员）" || strings.Contains(admin, "synthetic") || strings.Contains(admin, "伪造") {
			t.Fatal("unfiltered group failure")
		}
		if strings.HasPrefix(question, "演示") && !strings.HasSuffix(admin, "。「演示 文字 一二三四五六七八九十甲乙丙丁…」") {
			t.Fatal(admin)
		}
	}
}

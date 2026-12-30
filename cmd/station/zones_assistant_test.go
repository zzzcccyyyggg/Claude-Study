package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"wscompute/orca"
	"wscompute/wxbridge"
)

func assistMessage(id, text string) zoneInput {
	return zoneInput{Op: "message", Message: &wxbridge.Event{ID: id, Title: "主控", Side: "L", Text: text}}
}
func assistCommand(id, answer string) zoneInput {
	return zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{AssistantInput: orca.AssistantInput{Answer: answer}}}
}
func TestAssistantRoundTrip(t *testing.T) {
	f := newInflightFixture(t)
	f.view("主控", "旧")
	f.view("项目组(3)")
	q := bridgeTickInput{Screen: loopView("主控", "旧", "自检请求"), Dispatch: true}
	o := f.tick(q)
	users := o["assistants"].([]row)
	if len(users) != 1 || users[0]["next"] != "wait" || users[0]["can_compute"] != true {
		t.Fatal(o)
	}
	id := users[0]["id"].(string)
	if id != o["items"].([]row)[0]["id"] || !slices.Equal(users[0]["steps"].([]string), []string{"open", "list", "create", "before", "idle", "send"}) {
		t.Fatal(o)
	}
	f.reopen(true)
	f.reject(zoneInput{Op: "backend", ID: id, Backend: &orca.Frame{Kind: "wait"}})
	done := zoneInput{Op: "assistant", ID: id, Assistant: &assistantInput{UseResult: true}}
	f.reject(done)
	run := zoneInput{Op: "compute", ID: id, Task: "自检"}
	res := f.send(run, "completed")
	f.reopen(true)
	f.reject(run)
	if len(f.z.slots) > 0 {
		t.Fatal("replay reopened station")
	}
	st := zoneInput{Op: "assistant-status"}
	h := len(f.z.history.Events)
	item := f.send(st, st.Op)["items"].([]row)[0]
	if item["has_result"] != true || item["can_compute"] != false || len(f.z.history.Events) != h {
		t.Fatal(item)
	}
	out := f.send(done, "assistant")
	if out["next"] != "completed" || !slices.Equal(out["steps"].([]string), []string{"wait", "after"}) || out["handle"] != users[0]["handle"] {
		t.Fatal(out)
	}
	f.reopen(true)
	f.reject(done)
	reply := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if reply["request"] != id || !strings.Contains(reply["parts"].([]string)[0], res["result"].(string)) {
		t.Fatal(res, reply)
	}
	f.confirm(reply)
}

func TestAssistantIndependentHeads(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(assistMessage("one", "一号"), "forward")["id"].(string)
	second := f.send(assistMessage("two", "二号"), "forward")["id"].(string)
	other := f.send(assistMessage("three", "@codex 切换助手"), "forward")["id"].(string)
	group := f.send(inflightGroupInput(), "forward")["id"].(string)
	all := f.send(assistCommand("", ""), "assistant")["items"].([]row)
	if len(all) != 3 || all[0]["id"] != id || all[1]["id"] != other || all[2]["id"] != group || all[1]["handle"] == all[2]["handle"] {
		t.Fatal(all)
	}
	f.reject(assistCommand(second, "越过队首"))
	if rows := f.send(assistCommand("", ""), "assistant")["items"].([]row); len(rows) != 0 {
		t.Fatal(rows)
	}
	f.send(assistCommand(id, "已完成第一项"), "assistant")
	f.restart()
	next := f.send(assistCommand("", ""), "assistant")["items"].([]row)
	if len(next) != 1 || next[0]["id"] != second || next[0]["handle"] != all[0]["handle"] || slices.Contains(next[0]["steps"].([]string), "create") {
		t.Fatal(next)
	}
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.reject(assistCommand(other, "不该发送"))
	f.send(zoneInput{Op: "link"}, "linked")
	f.send(controlRoster("主控"), "roster")
	f.reject(assistCommand(group, "已撤销成员"))
	f.send(assistCommand(other, "独立回答"), "assistant")
	f.restart()
}

func TestAssistantModelReplace(t *testing.T) {
	f := collectionStart(t, false)
	launch := func(m string) row {
		id := f.send(assistMessage(m, m), "forward")["id"].(string)
		o := f.send(assistCommand(id, "好的"), "assistant")
		if o["next"] != "completed" {
			t.Fatal(o)
		}
		return o
	}
	first := launch("之前")
	change := assistMessage("change", "/模型 Demo-A HIGH")
	change.Mode = "close-failed"
	changed := f.send(change, "reply")
	if !strings.Contains(changed["text"].(string), "没关掉") {
		t.Fatal(changed)
	}
	f.restart()
	second := launch("之后")
	if first["handle"] == second["handle"] || !slices.Contains(second["steps"].([]string), "create") || second["choice"] != (wxbridge.ModelChoice{Agent: "claude", Model: "demo-a", Effort: "high"}) {
		t.Fatal(first, second)
	}
	third := launch("再来一次")
	if third["handle"] != second["handle"] || third["choice"] != second["choice"] {
		t.Fatal(third)
	}
	f.send(assistMessage("default", "/模型 默认"), "reply")
	last := launch("恢复")
	if last["handle"] == second["handle"] || last["choice"].(wxbridge.ModelChoice).Model != "" {
		t.Fatal(last)
	}
	f.restart()
	if len(f.z.turns) != 4 {
		t.Fatal("old undelivered replies were lost")
	}
}

func TestAssistantModelResetOnColdStart(t *testing.T) {
	f := newInflightFixture(t)
	roster := zoneInput{Op: "roster", Roster: json.RawMessage(`{"contacts":[{"name":"主控","agent":"codex","model":"configured","effort":"high"}]}`)}
	f.send(roster, "roster")
	f.send(assistMessage("override", "/模型 TEST minimal"), "reply")
	get := func() string {
		v, ok := f.z.wechat.ModelFor("主控", "codex")
		if !ok {
			t.Fatal(v)
		}
		return v.Model
	}
	if get() != "test" {
		t.Fatal(get())
	}
	f.reopen(true)
	if get() != "configured" {
		t.Fatal(get())
	}
	n := len(f.z.history.Events)
	f.reopen(false)
	if get() != "configured" || n != len(f.z.history.Events) {
		t.Fatal(n, get())
	}
}
func TestAssistantSameFrameModelBusy(t *testing.T) {
	f := collectionStart(t, false)
	f.send(controlRoster("主控"), "roster")
	f.view("主控", "旧")
	o := f.view("主控", "旧", "先做任务", "/模型 test high")
	if got := o["items"].([]row); len(got) != 2 || !strings.Contains(got[1]["text"].(string), "正在处理") {
		t.Fatal(o)
	}
	if got, _ := f.z.wechat.ModelFor("主控", "claude"); got.Model != "" {
		t.Fatal(got)
	}
	f.restart()
}

func TestAssistantPromptWait(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(assistMessage("one", "等待"), "forward")["id"].(string)
	q := assistCommand(id, "")
	q.Assistant.Blocked = "agent-interactive-prompt"
	got := f.send(q, "assistant")
	if got["next"] != "wait" || got["delay"] != 10 || !slices.Contains(got["signals"].([]string), "blocked") {
		t.Fatal(got)
	}
	f.reject(assistCommand(id, "太早了"))
	f.reject(zoneInput{Op: "compute", ID: id, Task: "自检"})
	f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
	f.restart()
	f.send(q, "assistant")
	if n := len(f.z.dispatch.notes); n != 2 {
		t.Fatal(f.z.dispatch.notes)
	}
	f.send(zoneInput{Op: "advance", Seconds: 10}, "flushed")
	f.send(assistCommand(id, "核对完成"), "assistant")
}

func TestAssistantModelHint(t *testing.T) {
	f := collectionStart(t, false)
	set := f.send(assistMessage("set", "/模型 PICKED"), "reply")
	id := f.send(assistMessage("msg", "任务"), "forward")["id"].(string)
	a := f.send(assistCommand(id, "Unknown model"), "assistant")
	if a["next"] != "completed" {
		t.Fatal(a)
	}
	confirmTextReply(f, set)
	r := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	f.confirm(r)
	h := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if h["kind"] != "model-hint" || !strings.Contains(h["parts"].([]string)[0], "picked") {
		t.Fatal(h)
	}
	f.restart()
}

func TestAssistantRejectInvalid(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(assistMessage("ask", "核对一下"), "forward")["id"].(string)
	query := zoneInput{Op: "assistant-status"}
	before := f.send(query, query.Op)
	q := assistCommand(id, "伪造")
	q.Assistant.Busy = true
	f.reject(q)
	f.reject(assistCommand("", "未指定目标"))
	f.reject(zoneInput{Op: "status", Assistant: &assistantInput{}})
	f.reject(zoneInput{Op: "assistant", ID: id, Task: "自检", Assistant: &assistantInput{}})
	if after := f.send(query, query.Op); !reflect.DeepEqual(before, after) {
		t.Fatal(before, after)
	}
	f.send(zoneInput{Op: "backend", ID: id, Backend: &orca.Frame{Kind: "open"}}, "backend")
	f.reject(assistCommand(id, "不得混用"))
	f.restart()
}

func TestAssistantMemberRevokedDuringWait(t *testing.T) {
	f := collectionStart(t, false)
	f.send(controlRoster("主控", "张三", "李四"), "roster")
	keep := f.send(inflightGroupInput(), "forward")["id"].(string)
	waiting := f.send(assistCommand(keep, ""), "assistant")
	other := inflightGroupInput()
	other.Message.ID, other.Message.Sender = "withdrawn", "李四"
	drop := f.send(other, "forward")["id"].(string)
	if f.send(controlRoster("主控", "张三"), "roster")["discarded"] != 1 {
		t.Fatal("wrong revocation")
	}
	f.restart()
	f.reject(assistCommand(drop, "已撤权"))
	if o := f.send(assistCommand(keep, "原对话继续"), "assistant"); o["handle"] != waiting["handle"] || o["next"] != "completed" {
		t.Fatal(o)
	}
	f.send(controlRoster("主控"), "roster")
	f.send(controlRoster("主控", "张三"), "roster")
	next := inflightGroupInput()
	next.Message.ID = "new-conversation"
	id := f.send(next, "forward")["id"].(string)
	if o := f.send(assistCommand(id, "新对话"), "assistant"); o["handle"] == waiting["handle"] || o["next"] != "completed" {
		t.Fatal(o)
	}
	f.restart()
}

package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"wscompute/wxbridge"
)

func loopView(name string, words ...string) *bridgeView {
	f := &bridgeView{Title: name, Group: strings.HasSuffix(name, ")")}
	for _, text := range words {
		e := wxbridge.Event{Side: "L", Text: text}
		if f.Group {
			e.Sender = "张三"
		}
		f.Rows = append(f.Rows, e)
	}
	return f
}
func (f *collectionFlow) tick(in bridgeTickInput) row {
	f.t.Helper()
	return f.send(zoneInput{Op: "bridge-tick", Tick: &in}, "bridge-tick")
}
func (f *collectionFlow) view(name string, words ...string) row {
	f.t.Helper()
	return f.tick(bridgeTickInput{Screen: loopView(name, words...)})
}

func TestBridgeTickTwoGroups(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "roster", Roster: json.RawMessage(`{"contacts":[{"name":"主控"}],"groups":[{"name":"甲组","self":"助手","members":["张三"],"agent":"codex"},{"name":"乙组","self":"助手","members":["张三"],"agent":"codex"}]}`)}, "roster")
	for _, p := range []string{"主控", "甲组(3)", "乙组(3)"} {
		if o := f.view(p, "已有内容"); o["selection"] != "prime" || len(o["items"].([]row)) != 0 {
			t.Fatal(o)
		}
	}
	f.view("主控", "已有内容")
	if o := f.tick(bridgeTickInput{Mentions: []string{"甲组", "乙组"}}); o["selection"] != "switch-unread" || o["to"] != "甲组" {
		t.Fatal(o)
	}
	v := loopView("甲组(3)", "已有内容", "@助手 请做检查")
	before := f.z.now
	o := f.tick(bridgeTickInput{Screen: v, Moving: true, Mentions: []string{"乙组"}})
	if o["read"] != false || o["selection"] != "read" {
		t.Fatal(o)
	}
	f.restart()
	o = f.tick(bridgeTickInput{Screen: v, ElapsedMS: 14999, Mentions: []string{"乙组"}})
	if items := o["items"].([]row); len(items) != 1 || items[0]["peer"] != "甲组" || items[0]["action"] != "forward" || !f.z.turns[items[0]["id"].(string)].dispatch.marks.Seen.Equal(before) {
		t.Fatal(o)
	}
	o = f.tick(bridgeTickInput{Mentions: []string{"乙组"}})
	if o["selection"] != "switch-unread" || o["to"] != "乙组" {
		t.Fatal(o)
	}
	o = f.view("乙组(3)", "已有内容", "@助手 今天状态")
	if items := o["items"].([]row); len(items) != 1 || items[0]["peer"] != "乙组" || items[0]["action"] != "forward" {
		t.Fatal(o)
	}
	if o = f.view("乙组(3)", "已有内容", "@助手 今天状态"); len(o["items"].([]row)) != 0 {
		t.Fatal(o)
	}
	f.restart()
	if len(f.z.turns) != 2 {
		t.Fatal(f.z.turns)
	}
}

func TestBridgeTickInterrupted(t *testing.T) {
	for _, png := range []bool{false, true} {
		f := newInflightFixture(t)
		f.send(controlRoster("主控"), "roster")
		frame := func(n int) bridgeTickInput {
			lines := []string{"之前记录", "询问状态", "最后请求", "之后消息"}
			q := bridgeTickInput{ElapsedMS: 1250}
			if png {
				q.Panel = interruptedFrame(t, "主控", lines[:n])
			} else {
				q.Screen = loopView("主控", lines[:n]...)
			}
			return q
		}
		f.tick(frame(1))
		f.reopen(true)
		if o := f.tick(frame(3)); len(o["items"].([]row)) != 2 {
			t.Fatal(png, o)
		}
		at := f.z.now
		mark := f.stored().Incoming
		if mark == nil || mark.Tick == nil || mark.Bubble != 2 || mark.Panel != nil {
			t.Fatal(png, mark)
		}
		f.reopen(false)
		if !f.z.now.Equal(at) || len(f.z.turns) != 1 || len(f.z.dispatch.notes) != 2 || f.z.dispatch.notes[1].kind != "restarted" {
			t.Fatal(png, f.z.now, at, f.z.turns, f.z.dispatch.notes)
		}
		f.reopen(true)
		if o := f.tick(frame(4)); len(o["items"].([]row)) != 1 || !strings.Contains(o["items"].([]row)[0]["body"].(string), "之后消息") {
			t.Fatal(png, o)
		}
		f.reopen(true)
		if len(f.z.turns) != 2 {
			t.Fatal(png, f.z.turns)
		}
	}
}
func TestBridgeTickReconnect(t *testing.T) {
	f := collectionStart(t, false)
	f.view("主控", "已有内容")
	f.view("项目组(3)", "已有内容")
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	o := f.view("主控", "已有内容", "离线问题")
	if items := o["items"].([]row); len(items) != 1 || items[0]["reason"] != "not-ready" || o["state"] != "not-ready" || len(f.z.turns) > 0 {
		t.Fatal(o)
	}
	f.send(zoneInput{Op: "link"}, "linked")
	f.restart()
	before := f.tick(bridgeTickInput{ElapsedMS: 29999, Screen: loopView("主控", "已有内容", "离线问题", "再问一次")})
	if before["state"] != "not-ready" || len(f.z.turns) != 0 {
		t.Fatal(before)
	}
	after := f.tick(bridgeTickInput{ElapsedMS: 1})
	if after["exit_code"] != 4 || len(f.z.dispatch.notes) != 1 || f.z.dispatch.notes[0].kind != "connected" || f.z.dispatch.notes[0].to != "主控" {
		t.Fatal(after, f.z.dispatch.notes)
	}
	f.restart()
	if o = f.view("主控", "已有内容", "离线问题", "再问一次", "已重发"); o["state"] != "running" || len(o["items"].([]row)) != 1 || len(f.z.turns) != 1 {
		t.Fatal(o)
	}
}

func TestBridgeTickStatus(t *testing.T) {
	f := collectionStart(t, false)
	n := int64(44)
	f.tick(bridgeTickInput{Screen: loopView("主控", "不公开"), FreeMB: &n})
	q := zoneInput{Op: "bridge-status"}
	before := f.send(q, q.Op)
	if before["sendq"] != 1 || before["contacts"] != 1 || before["groups"] != 1 || len(f.z.history.Events) != 1 {
		t.Fatal(before)
	}
	raw, _ := json.Marshal(before)
	if strings.Contains(string(raw), "主控") || strings.Contains(string(raw), "不公开") {
		t.Fatal(before)
	}
	f.tick(bridgeTickInput{ElapsedMS: 9999, Screen: loopView("项目组(3)")})
	if !reflect.DeepEqual(before, f.send(q, q.Op)) {
		t.Fatal(before)
	}
	f.tick(bridgeTickInput{ElapsedMS: 1})
	if reflect.DeepEqual(before, f.send(q, q.Op)) {
		t.Fatal(before)
	}
	f.restart()
}
func TestBridgeTickArchive(t *testing.T) {
	f := collectionStart(t, false)
	expired := f.z.now.Add(-31 * 24 * time.Hour)
	f.z.delivery.unsent = []failedText{{at: expired, peer: "A"}, {at: expired, peer: "B"}, {at: expired, peer: "A"}, {at: f.z.now, id: "keep", peer: "A"}}
	f.view("主控")
	if len(f.z.delivery.unsent) != 1 || f.z.delivery.unsent[0].id != "keep" {
		t.Fatal(f.z.delivery.unsent)
	}
}

func TestBridgeTickOffscreen(t *testing.T) {
	f := collectionStart(t, false)
	f.view("主控", "昨日")
	f.view("项目组(3)", "@助手 旧消息", "第二条", "昨天的计划", "已经结束")
	f.view("主控", "昨日")
	f.tick(bridgeTickInput{Mentions: []string{"项目组"}})
	o := f.view("项目组(3)", "@助手 旧消息", "其他内容", "普通消息", "下次再看")
	if o["alignment"] != "lost" || len(f.z.dispatch.notes) != 1 || f.z.dispatch.notes[0].to != "主控" || !strings.Contains(f.z.dispatch.notes[0].text, "项目组") {
		t.Fatal(o, f.z.dispatch.notes)
	}
}

func TestBridgeTickReject(t *testing.T) {
	f := newInflightFixture(t)
	start := f.z.now
	v := loopView("主控", "新消息")
	f.reject(zoneInput{Op: "bridge-status", Tick: &bridgeTickInput{}})
	f.reject(zoneInput{Op: "bridge-tick", ID: "unexpected", Tick: &bridgeTickInput{}})
	for _, in := range []bridgeTickInput{
		{ElapsedMS: -1}, {ElapsedMS: 3600001}, {Window: "unknown"}, {Screen: v, Panel: &panelInput{}}, {ElapsedMS: 2000, List: &bridgeList{PNG: []byte("broken")}},
		{Screen: &bridgeView{Title: "主控", Rows: []wxbridge.Event{{Side: "L", ID: "injected"}}}},
		{Screen: &bridgeView{Title: "主控", Rows: []wxbridge.Event{{Side: "L", Attachment: &wxbridge.Attachment{Name: "bad.txt", Data: []byte{0xff, 0xfe, 0x12}}}}}},
	} {
		f.reject(zoneInput{Op: "bridge-tick", Tick: &in})
	}
	if !f.z.now.Equal(start) || f.z.loop.serial != 0 {
		t.Fatal(f.z.now, f.z.loop.serial)
	}
}

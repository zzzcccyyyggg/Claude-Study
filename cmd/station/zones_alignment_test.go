package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
	"wscompute/wxbridge"
)

const privateLostPrompt = "画面对不上，可能漏了消息；没收到「已送达」的请重发"

func privateLostView(name string) *bridgeView {
	v := loopView(name, "上一段答复", "请求可能遗漏", "下一条提问")
	v.Rows[0].Side = "R"
	return v
}

func privateLostReply(t *testing.T, out row, to string) row {
	t.Helper()
	items := out["items"].([]row)
	if out["alignment"] != "lost" || len(items) != 1 || items[0]["action"] != "reply" || items[0]["reason"] != "lost-alignment" ||
		items[0]["to"] != to || items[0]["text"] != privateLostPrompt || items[0]["id"] != nil {
		t.Fatal("expected just the private warning", out)
	}
	return items[0]
}

func TestPrivateLostAlignment(t *testing.T) {
	f := collectionStart(t, false)
	f.view("主控", "较早记录")
	f.view("项目组(3)", "群聊基线")
	got := f.tick(bridgeTickInput{ElapsedMS: 10000, Screen: privateLostView("主控")})
	warning := privateLostReply(t, got, "主控")
	status := f.send(zoneInput{Op: "bridge-status"}, "bridge-status")
	if status["last_in"] != int64(0) || !slices.Equal(status["notes"].([]string), []string{"lost-alignment"}) ||
		status["sendq"] != 1 || len(f.z.turns) != 0 {
		t.Fatal("a warning is not an incoming message", status)
	}
	tree := turnsSnapshot(f)
	var sendq []nativeReply
	if err := json.Unmarshal(tree[completedSendq], &sendq); err != nil || len(sendq) != 1 || sendq[0].To != "主控" || sendq[0].Kind != "" || sendq[0].Text != privateLostPrompt {
		t.Fatal("expected one ordinary private text", err, sendq)
	}
	var file struct {
		LastIn *int64
		Notes  []string
	}
	if err := json.Unmarshal(tree[nativeRoot+"status.json"], &file); err != nil || file.LastIn != nil || !slices.Equal(file.Notes, []string{"lost-alignment"}) {
		t.Fatal("unexpected exported status", err, file)
	}
	// The stored screen and its one pending text survive both projections.
	// Only the transcript restores the live process's notes.
	f.restart()
	for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false), hostCycle(t, f, true), f} {
		id := confirmTextReply(g, warning)
		g.restart()
		g.reject(zoneInput{Op: "ack", ID: id})
		repeated := g.tick(bridgeTickInput{Screen: privateLostView("主控"), ElapsedMS: 60000})
		if repeated["read"] != true || repeated["alignment"] != "overlap" || len(repeated["items"].([]row)) != 0 || g.z.sendCount() != 0 || len(g.z.turns) != 0 ||
			!g.z.dispatch.lastIn.IsZero() {
			t.Fatal("replayed the lost frame on restart", repeated)
		}
		g.reject(zoneInput{Op: "dispatch-peek"})
	}
	if s := f.send(assistMessage("check", "/桥"), "reply"); !strings.Contains(s["text"].(string), "最近的问题：画面对不上，可能漏了消息") {
		t.Fatal("missing alignment issue from /桥", s)
	}
	next := privateLostView("主控")
	next.Rows = append(next.Rows, wxbridge.Event{Side: "L", Text: "已重新发送"})
	items := f.tick(bridgeTickInput{Screen: next})["items"].([]row)
	if len(items) != 1 || items[0]["action"] != "forward" || !strings.Contains(items[0]["body"].(string), "已重新发送") || len(f.z.turns) != 1 {
		t.Fatal("real resend must be admitted once", items)
	}
	f.restart()
}

func TestPrivateLostAlignmentPanel(t *testing.T) {
	f := collectionStart(t, false)
	observe := func(id string, words ...string) row {
		return f.send(zoneInput{Op: "observe", ID: id, Panel: interruptedFrame(t, "主控", words)}, "observed")
	}
	observe("initial", "很早的内容")
	confirmTextReply(f, f.send(assistMessage("real", "/状态"), "reply"))
	last := f.z.dispatch.lastIn
	f.tick(bridgeTickInput{ElapsedMS: 25000})
	warning := privateLostReply(t, observe("replace", "顶端半截", "/暂停", "/确认"), "主控")
	f.restart()
	if len(observe("again", "顶端半截", "/暂停", "/确认")["items"].([]row)) != 0 || !last.Equal(f.z.dispatch.lastIn) || f.z.wechat.Mode() != "auto" ||
		!slices.Equal(f.z.delivery.problems, []string{"lost-alignment"}) {
		t.Fatal("command-like history must not be processed", f.z.bridgeStatusFile())
	}
	confirmTextReply(f, warning)
}

func TestPrivateLostAlignmentVisit(t *testing.T) {
	f := collectionStart(t, false)
	f.send(turnsRoster("主控", "同事"), "roster")
	f.view("主控", "从这里开始")
	f.view("同事", "上周")
	f.view("项目组(3)", "群消息")
	f.view("主控", "从这里开始")
	if o := f.tick(bridgeTickInput{ElapsedMS: 300000}); o["selection"] != "switch-visit" || o["to"] != "同事" {
		t.Fatal(o)
	}
	o := f.tick(bridgeTickInput{Screen: privateLostView("同事")})
	warning := privateLostReply(t, o, "同事")
	if o["selection"] != "switch-back" || o["to"] != "主控" || o["outbox_to"] != "同事" {
		t.Fatal("warning changed the active chat or destination", o)
	}
	f.restart()
	confirmTextReply(f, warning)
}

func TestPrivateLostAlignmentGroup(t *testing.T) {
	f := collectionStart(t, false)
	f.view("主控", "旧私聊")
	f.view("项目组(3)", "很久以前")
	o := f.tick(bridgeTickInput{ElapsedMS: 10000, Screen: loopView("项目组(3)", "闲聊", "@助手 仅限群任务")})
	items := o["items"].([]row)
	if o["alignment"] != "lost" || len(items) != 2 || items[0]["reason"] != "no-at" || items[1]["action"] != "forward" ||
		items[1]["peer"] != "项目组" || len(f.z.turns) != 1 || len(f.z.delivery.problems) != 0 || !f.z.dispatch.lastIn.Equal(f.z.now) {
		t.Fatal("group recovery must not become a private warning", o)
	}
	f.restart()
	if f.z.sendCount() != 1 || f.z.dispatch.notes[0].to != "项目组" || f.z.dispatch.notes[0].kind != "ack" {
		t.Fatal("unexpected group outbox", f.z.dispatch.notes)
	}
}

// Fixed results captured from the unmodified revision-40 implementation.
// These operations use the same chat semantics in revision 39.
func TestPrivateLostAlignmentOldHistory(t *testing.T) {
	for _, rev := range []uint8{39, 40} {
		h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC()}
		for _, item := range []struct {
			q      zoneInput
			digest string
		}{
			{zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Screen: loopView("主控", "较早记录")}}, "06d3eaba665e760ded681fd5ee75f815c8b58aeae5b5ac04b59cc15e3d70b8e6"},
			{zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{Screen: loopView("项目组(3)", "群聊基线")}}, "5a82816106346d32a6653cf74d7c972792378b20c81913d6cef9255b57fcd0f3"},
			{zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{ElapsedMS: 10000, Screen: privateLostView("主控")}}, "51735cc197ad24136fd3186e7a2d61e2bb752ac29d5d7a70e70470b68aef29bf"},
			{assistMessage("check", "/桥"), "f3c1e1b3682dd3ef1fccef707d7a30f03f54f302fcee0c874f0fd9e7eabc96e8"},
		} {
			data, err := hex.DecodeString(item.digest)
			if err != nil || len(data) != 32 {
				t.Fatal("bad v40 fixture")
			}
			h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: rev, Request: item.q, Result: [32]byte(data)})
		}
		prefix := nativeJSON(h.Events)
		f, err := replayConnectionHistory(t, h)
		if err != nil {
			t.Fatal(rev, err)
		}
		if len(f.z.delivery.problems) != 0 || f.z.loop.status["last_in"] != int64(1700000010) || f.z.dispatch.notes[0].text != "会话记录未能对齐，缺少回复时请重新发送。" {
			t.Fatal("rewrote legacy warning", rev, f.z.loop.status)
		}
		o := f.tick(bridgeTickInput{ElapsedMS: 10000, Screen: loopView("主控", "屏幕已变", "另一条问题")})
		privateLostReply(t, o, "主控")
		f.restart()
		history := f.z.history
		n := len(h.Events)
		if !bytes.Equal(prefix, nativeJSON(history.Events[:n])) || history.Events[n].Revision != zoneRevision || f.z.loop.status["last_in"] != int64(1700000010) ||
			!slices.Equal(f.z.delivery.problems, []string{"lost-alignment"}) || f.z.sendCount() != 3 {
			t.Fatal("legacy rows changed or leaked into new reads", rev, f.z.loop.status)
		}
		f.tick(bridgeTickInput{})
		history.Events[n+1].Revision = 40
		if _, err := replayConnectionHistory(t, history); err == nil {
			t.Fatal("accepted version downgrade after v41")
		}
	}
}

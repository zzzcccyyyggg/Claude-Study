package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

func disconnectedFlow(t *testing.T) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "roster", Roster: json.RawMessage(`{
	"contacts":[{"name":"甲"},{"name":"乙"},{"name":"未发言"}],
	"groups":[{"name":"甲组","self":"助手","members":["张三","李四"],"agent":"codex"},
			  {"name":"乙组","self":"助手","members":["张三","李四"],"agent":"codex"}]}`)}, "roster")
	tick := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}})
	if tick["state"] != "not-ready" || tick["why"] != "no-orca" {
		t.Fatal(tick)
	}
	return f
}

func disconnectedMsg(id, peer, member string) zoneInput {
	e := &wxbridge.Event{ID: id, Title: peer, Sender: member, Side: "L", Text: "离线请求"}
	if member != "" {
		e.Title += "(4)"
		e.Text = "@助手 " + e.Text
	}
	return zoneInput{Op: "message", Message: e}
}

func checkDisconnected(f *collectionFlow, id, peer, member string, reply bool) {
	f.t.Helper()
	want := "drop"
	if reply {
		want = "reply"
	}
	before := len(f.z.dispatch.notes)
	got := f.send(disconnectedMsg(id, peer, member), want)
	if got["reason"] != "not-ready" || len(f.z.queue.Pending()) != 0 || len(f.z.turns) != 0 {
		f.t.Fatalf("blocked message reached dispatcher: %#v", got)
	}
	if !reply {
		if got["text"] != nil || len(f.z.dispatch.notes) != before {
			f.t.Fatal("duplicate reminder", got, f.z.dispatch.notes)
		}
		return
	}
	wantText := "微信桥还没连上工作区，这条没有转过去：" + wxbridge.ConnectionText("no-orca")
	if member != "" {
		wantText = member + "：微信桥还没连上工作区，这条没有转过去，等一会儿再发"
	}
	if got["to"] != peer || got["text"] != wantText || len(f.z.dispatch.notes) != before+1 {
		f.t.Fatal("missing or misdirected reminder", got, f.z.dispatch.notes)
	}
	n := f.z.dispatch.notes[before]
	if n.to != peer || n.peer != peer || n.member != member || n.text != wantText {
		f.t.Fatal("wrong notice owner or body", n)
	}
}

func connectionFile(f *collectionFlow) row {
	f.t.Helper()
	before := len(f.z.history.Events)
	got := f.send(zoneInput{Op: "bridge-status-file"}, "bridge-status-file")
	if len(f.z.history.Events) != before {
		f.t.Fatal("status read changed history")
	}
	return got
}

func checkRestoredPeers(f *collectionFlow, want ...string) {
	f.t.Helper()
	var restored []string
	for _, n := range f.z.dispatch.notes {
		if n.kind == "connected" {
			if n.member != "" || n.to != n.peer || !strings.Contains(n.text, "重发") {
				f.t.Fatal("reconnect notice to non-private recipient or without resend advice", n)
			}
			restored = append(restored, n.to)
		}
	}
	if !slices.Equal(restored, want) || len(f.z.turns) != 0 || len(f.z.queue.Pending()) != 0 {
		f.t.Fatal("unexpected reconnect recipients or automatic retransmission", restored, f.z.turns)
	}
}

func TestZoneConnectionPrivateWindow(t *testing.T) {
	f := disconnectedFlow(t)
	checkDisconnected(f, "a0", "甲", "", true)
	f.tick(bridgeTickInput{ElapsedMS: 59000})
	checkDisconnected(f, "b59", "乙", "", true)
	f.restart()
	// The first notice to a new private contact resets the shared timer.
	f.tick(bridgeTickInput{ElapsedMS: 1000})
	checkDisconnected(f, "a60", "甲", "", false)
	f.tick(bridgeTickInput{ElapsedMS: 59000})
	checkDisconnected(f, "a119", "甲", "", true)
	s := connectionFile(f)
	if s["state"] != "not-ready" || s["why"] != "no-orca" || s["current"] != nil || s["sendq"] != 3 ||
		!reflect.DeepEqual(s["queued"], map[string]int{}) || s["contacts"] != 3 || s["groups"] != 2 {
		t.Fatal(s)
	}
	f.restart()
	before := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{}, ElapsedMS: 29999})
	if before["state"] != "not-ready" || before["recheck"] != false {
		t.Fatal("early reconnect", before)
	}
	checkRestoredPeers(f)
	after := f.tick(bridgeTickInput{ElapsedMS: 1})
	if after["recheck"] != true || after["exit_code"] != 4 {
		t.Fatal("missed recheck", after)
	}
	checkRestoredPeers(f, "甲", "乙")
	f.restart()
	if tick := f.tick(bridgeTickInput{}); tick["state"] != "running" || connectionFile(f)["why"] != nil {
		t.Fatal(tick)
	}
	checkRestoredPeers(f, "甲", "乙")
	for _, peer := range []string{"甲", "乙", "甲", "甲", "乙"} {
		n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if n["to"] != peer {
			t.Fatal("notice order", n)
		}
		f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.send(disconnectedMsg("resent", "乙", ""), "forward")
}

func TestZoneConnectionGroupTimersAndPrivateRecovery(t *testing.T) {
	f := disconnectedFlow(t)
	for _, msg := range []zoneInput{disconnectedMsg("foreign", "甲组", "非成员"), disconnectedMsg("no-at", "甲组", "张三")} {
		if msg.Message.ID == "no-at" {
			msg.Message.Text = "普通群消息"
		}
		f.send(msg, "drop")
	}
	if len(f.z.dispatch.notes) != 0 {
		t.Fatal("unauthorized or irrelevant group message created a notice")
	}
	checkDisconnected(f, "ga", "甲组", "张三", true)
	f.tick(bridgeTickInput{ElapsedMS: 59000})
	checkDisconnected(f, "gb", "乙组", "李四", true)
	checkDisconnected(f, "p", "甲", "", true)
	checkDisconnected(f, "ga-later", "甲组", "李四", false)
	f.tick(bridgeTickInput{ElapsedMS: 1000})
	checkDisconnected(f, "ga60", "甲组", "李四", true)
	checkDisconnected(f, "gb60", "乙组", "张三", false)
	f.restart()
	if tick := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{}, ElapsedMS: 29000}); tick["exit_code"] != 4 {
		t.Fatal(tick)
	}
	checkRestoredPeers(f, "甲")
}

func TestZoneConnectionConfigurationAndIdle(t *testing.T) {
	f := collectionStart(t, false)
	for _, tc := range []struct {
		cfg   string
		names []string
		why   string
	}{
		{`{"worktree":false,"targets":{}}`, nil, "bad-worktree"},
		{`{"targets":{"codex":{"environment":"ws03"}}}`, []string{"ws03"}, "bad-targets"},
		{"", []string{"ws02", "ws01", "ws02"}, "many-orca"},
		{"", []string{"ws02"}, "no-orca"},
		{`{"targets":{"codex":{"environment":"ws01"}}}`, []string{}, ""},
	} {
		c := &bridgeConnectionInput{Environments: tc.names, Restart: true}
		if tc.cfg != "" {
			c.Config = json.RawMessage(tc.cfg)
		}
		tick := f.tick(bridgeTickInput{Connection: c})
		s := connectionFile(f)
		if tc.why != "" {
			if tick["why"] != tc.why || s["state"] != "not-ready" || s["why"] != tc.why || s["current"] != nil {
				t.Fatal(tick, s)
			}
		} else if tick["state"] != "running" || s["why"] != nil {
			t.Fatal(tick, s)
		}
	}
	tick := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{NoPeers: true, Restart: true}, Screen: loopView("主控", "历史", "不可处理")})
	s := connectionFile(f)
	if tick["why"] != "no-peers" || s["state"] != "not-ready" || s["why"] != "no-peers" || s["contacts"] != 0 || s["groups"] != 0 ||
		s["current"] != nil || s["queued"] != 0 || s["lastIn"] != nil || len(f.z.turns) != 0 {
		t.Fatal(tick, s)
	}
	f.restart()
	if again := connectionFile(f); !reflect.DeepEqual(s, again) {
		t.Fatal("empty roster did not survive replay", s, again)
	}
	if dropped := f.send(collectionMsg("ignored"), "drop"); dropped["reason"] != "unavailable" {
		t.Fatal("idle service tried to reply", dropped)
	}
	if early := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{}, ElapsedMS: 4999}); early["result"] != "idle" || early["wait_ms"] != int64(1) {
		t.Fatal("empty roster polled early", early)
	}
	if due := f.tick(bridgeTickInput{ElapsedMS: 1}); due["exit_code"] != 4 || due["result"] != "reload" {
		t.Fatal("idle service missed roster change", due)
	}
	f.tick(bridgeTickInput{})
	if s = connectionFile(f); s["state"] != "running" || s["contacts"] != 1 || s["groups"] != 1 || s["why"] != nil {
		t.Fatal(s)
	}
}

func TestZoneConnectionScreenAndRevocation(t *testing.T) {
	f := collectionStart(t, false)
	first := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}, Screen: loopView("主控", "历史")})
	if len(first["items"].([]row)) != 0 {
		t.Fatal("baseline was treated as a request", first)
	}
	f.view("项目组(3)", "历史")
	next := f.view("主控", "历史", "离线问题")
	items := next["items"].([]row)
	if len(items) != 1 || items[0]["reason"] != "not-ready" || items[0]["action"] != "reply" || len(f.z.dispatch.notes) != 1 {
		t.Fatal(next)
	}
	if again := f.view("主控", "历史", "离线问题"); len(again["items"].([]row)) != 0 {
		t.Fatal(again)
	}
	stale := f.z.dispatch.notes[0].id
	f.send(controlRoster("新主控"), "roster")
	f.restart()
	f.send(controlRoster("主控", "张三"), "roster")
	f.tick(bridgeTickInput{ElapsedMS: 30000, Connection: &bridgeConnectionInput{}})
	f.tick(bridgeTickInput{})
	checkRestoredPeers(f)
	if len(f.z.dispatch.notes) != 0 {
		t.Fatal("withdrawn recipient inherited old notices", f.z.dispatch.notes)
	}
	f.reject(zoneInput{Op: "ack", ID: stale})
}

func TestZoneConnectionStickyAndTimedRecheck(t *testing.T) {
	f := collectionStart(t, false)
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{}})
	// A running bridge does not rediscover environments for every message.
	empty := &bridgeConnectionInput{Environments: []string{}}
	ready := f.tick(bridgeTickInput{Connection: empty, ElapsedMS: 30000})
	if ready["state"] != "running" || ready["recheck"] != false {
		t.Fatal(ready)
	}
	f.restart()
	if again := f.tick(bridgeTickInput{ElapsedMS: 30000}); again["state"] != "running" {
		t.Fatal(again)
	}
	if forced := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}, Restart: true}}); forced["why"] != "no-orca" {
		t.Fatal(forced)
	}
	bad := &bridgeConnectionInput{Config: json.RawMessage(`{"targets":{}}`)}
	if before := f.tick(bridgeTickInput{ElapsedMS: 29999, Connection: bad}); before["why"] != "no-orca" || before["recheck"] != false {
		t.Fatal("configuration leaked before the next probe", before)
	}
	if after := f.tick(bridgeTickInput{ElapsedMS: 1}); after["recheck"] != true || after["why"] != "bad-targets" ||
		after["exit_code"] != 0 || connectionFile(f)["why"] != "bad-targets" {
		t.Fatal("failed probe did not update the visible reason", after)
	}
	got := f.send(collectionMsg("after-probe"), "reply")
	if got["text"] != "微信桥还没连上工作区，这条没有转过去："+wxbridge.ConnectionText("bad-targets") {
		t.Fatal(got)
	}
}

func TestZoneConnectionHoldsOrdinaryReplies(t *testing.T) {
	f := collectionStart(t, false)
	msg := f.send(collectionMsg("before"), "forward")
	f.send(zoneInput{Op: "act", ID: msg["id"].(string), Answer: "此前答复"}, "completed")
	old := f.send(zoneInput{Op: "peek"}, "outbox")
	ack := zoneInput{Op: "ack", ID: old["id"].(string)}
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}})
	f.reject(ack)
	f.reject(zoneInput{Op: "peek"})
	f.reject(zoneInput{Op: "dispatch-peek"})
	r := f.send(collectionMsg("during"), "reply")
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["kind"] != "not-ready" || n["to"] != "主控" || !slices.Equal(n["parts"].([]string), []string{r["text"].(string)}) {
		t.Fatal("disconnected delivery exposed the wrong content", n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	f.reject(zoneInput{Op: "dispatch-peek"})
	f.restart()
	f.reject(ack)
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{}, ElapsedMS: 30000})
	f.tick(bridgeTickInput{})
	if resumed := f.send(zoneInput{Op: "dispatch-peek"}, "outbox"); !reflect.DeepEqual(old, resumed) {
		t.Fatal("ordinary receipt changed during disconnect", resumed)
	}
	f.send(ack, "ack")
	if n = f.send(zoneInput{Op: "dispatch-peek"}, "notice"); n["kind"] != "connected" || n["to"] != "主控" {
		t.Fatal(n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestZoneConnectionPauseAndAuthorization(t *testing.T) {
	f := collectionStart(t, false)
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}})
	f.send(zoneInput{Op: "mode", Mode: "manual", Sequence: 1}, "mode")
	f.tick(bridgeTickInput{})
	if state := connectionFile(f); state["manual"] != true || state["state"] != "paused" || state["why"] != "no-orca" {
		t.Fatal(state)
	}
	if r := f.send(collectionMsg("quiet"), "drop"); r["reason"] != "paused" || len(f.z.dispatch.notes) != 0 {
		t.Fatal(r)
	}
	r := f.send(dispatchMsg("resume", "/继续"), "reply")
	if r["text"] != "已恢复。不过微信桥还没连上工作区，发的话转不过去："+wxbridge.ConnectionText("no-orca") {
		t.Fatal(r)
	}
	checkDisconnected(f, "after", "主控", "", true)
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	ack := zoneInput{Op: "ack", ID: n["id"].(string)}
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.reject(ack)
	f.reject(zoneInput{Op: "dispatch-peek"})
	// A matching static target must not restore an actual revoked grant.
	attempt := &bridgeConnectionInput{Config: json.RawMessage(`{"targets":{"claude":{"environment":"ws01"}}}`), Restart: true}
	if tick := f.tick(bridgeTickInput{Connection: attempt}); tick["state"] != "not-ready" || tick["why"] != "no-orca" {
		t.Fatal(tick)
	}
	if r := f.send(collectionMsg("revoked"), "drop"); r["reason"] != "unavailable" {
		t.Fatal(r)
	}
	f.restart()
	f.reject(ack)
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestZoneConnectionAppliedTargets(t *testing.T) {
	f := collectionStart(t, false)
	cfg := json.RawMessage(`{"quote":"inline","outAuto":false,"worktree":"branch:group","targets":{"codex":{"environment":"ws01","worktree":"name:private"}}}`)
	s := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Config: cfg, Environments: []string{}}})
	if s["why"] != "" || s["state"] != "running" {
		t.Fatal(s)
	}
	check := func() {
		t.Helper()
		if !f.z.wechat.SavedMode().Inline || f.z.outbound.Automatic() {
			t.Fatal("quote or outbound setting lost")
		}
		q := func(id string) zoneInput { return zoneInput{Op: "assistant-status", Mode: "target", ID: id} }
		f.reject(q("ext-claude"))
		for key, want := range map[string]string{"ext-codex": "name:private", "ext-codex-g1": "branch:group"} {
			got := f.send(q(key), "assistant-status")
			if got["worktree"] != want {
				t.Fatal(got)
			}
		}
		tree := turnsSnapshot(f)
		var saved bridgeConfig
		if json.Unmarshal(tree[nativeRoot+"config.json"], &saved) != nil ||
			saved.Worktree != "branch:group" || len(saved.Targets) == 0 {
			t.Fatal("applied settings replaced by an unapplied sample")
		}
	}
	check()
	f.tick(bridgeTickInput{ElapsedMS: 30000, Connection: &bridgeConnectionInput{Config: json.RawMessage(`{}`)}})
	f.restart()
	check()
	r := f.send(collectionMsg("target-only"), "forward")
	if r["thread"] != "ext-codex" || r["agent"] != "codex" {
		t.Fatal(r)
	}
}

func TestZoneConnectionInvalidSampleDoesNotAdvance(t *testing.T) {
	f := collectionStart(t, false)
	before := f.z.now
	for _, cfg := range []string{`{"quote":"inline","quote":"drop"}`, `{"targets":{"CODEX":{},"codex":{}}}`, strings.Repeat(" ", 16<<10) + "{}"} {
		f.reject(zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{ElapsedMS: 1000, Connection: &bridgeConnectionInput{Config: json.RawMessage(cfg)}}})
	}
	if f.z.now != before || f.z.loop.connection != nil {
		t.Fatal("invalid sample changed state")
	}
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}})
	if _, e := f.z.nativeSnapshot(); e == nil {
		t.Fatal("export could silently grant a route")
	}
}

func TestZoneConnectionSuspendsOutputPoll(t *testing.T) {
	f := collectionStart(t, false)
	const file = "等待恢复.txt"
	f.send(directoryPut(file, "held"), "workspace-output")
	f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{}}})
	for range 4 {
		scanOutputs(f, 1)
		f.send(directoryOp("poll"), "workspace-output")
	}
	outputState(f, file, "pending")
	f.restart()
	if r := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{}}); r["exit_code"] != 4 {
		t.Fatal(r)
	}
	f.tick(bridgeTickInput{})
	scanOutputs(f, 2)
	got := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	a, ok := got["attachment"].(*labFile)
	if !ok || a.Name != file || string(a.Data) != "held" {
		t.Fatal(got)
	}
	f.send(zoneInput{Op: "ack", ID: got["id"].(string)}, "ack")
	outputState(f, file, "sent")
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestZoneConnectionPinsPendingDirectory(t *testing.T) {
	f := collectionStart(t, false)
	switchTree := func(tree, want string) {
		t.Helper()
		s := f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Restart: true, Config: json.RawMessage(`{"worktree":"branch:` + tree + `"}`)}})
		if s["why"] != want {
			t.Fatal(s)
		}
	}
	switchTree("first", "")
	id := f.send(collectionMsg("original"), "forward")["id"].(string)
	first := f.send(assistCommand(id, ""), "assistant")
	if first["next"] != "wait" {
		t.Fatal(first)
	}
	switchTree("second", "bad-targets")
	f.restart()
	f.reject(assistCommand(id, "错误目录"))
	switchTree("first", "")
	done := f.send(assistCommand(id, "已收取"), "assistant")
	if done["next"] != "completed" || done["handle"] != first["handle"] {
		t.Fatal(done)
	}
	f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
	switchTree("second", "")
	f.restart()
	second := f.send(collectionMsg("later"), "forward")["id"].(string)
	opened := f.send(assistCommand(second, ""), "assistant")
	if opened["next"] != "wait" || opened["handle"] == first["handle"] || !slices.Contains(opened["steps"].([]string), "create") {
		t.Fatal(opened)
	}
}

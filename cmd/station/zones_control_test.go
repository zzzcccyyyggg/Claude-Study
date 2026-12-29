package main

import (
	"encoding/json"
	"testing"

	"wscompute/wxbridge"
)

func controlRoster(contact string, members ...string) zoneInput {
	rows := row{"contacts": []row{{"name": contact}}}
	if len(members) > 0 {
		rows["groups"] = []row{{"name": "项目组", "self": "助手", "members": members, "agent": "codex"}}
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		panic(err)
	}
	return zoneInput{Op: "roster", Roster: raw}
}

func TestZonesControlLifecycleAndStationMode(t *testing.T) {
	f := startZoneFlow(t)
	for _, q := range []zoneInput{
		{Op: "zone-status"}, {Op: "zone-start", Zone: "invalid"}, {Op: "zone-stop", Zone: "work", Answer: "bad"},
		{Op: "zone-stop", Zone: "work", Roster: json.RawMessage("null")}, {Op: "station-mode", Mode: "auto"},
		{Op: "station-mode", Mode: "multi", Slot: 2}, {Op: "station-mode", Mode: "multi", Params: []string{"extra"}},
		{Op: "roster"}, {Op: "roster", Roster: json.RawMessage("null")},
	} {
		f.refuse(q)
	}
	f.step("selected", zoneInput{Op: "select", Slot: 2})
	z := f.z
	if _, e := z.manager.RouteStation(z.comm, z.work, 1); e == nil {
		t.Fatal("bypassed single mode")
	}
	change := f.step("station-mode", zoneInput{Op: "station-mode", Mode: "multi"})
	if change["slot"] != 2 || change["mode"] != "multi" {
		t.Fatal(change)
	}
	if s, e := z.manager.RouteStation(z.comm, z.work, 1); e != nil || s.Slot != 1 {
		t.Fatal(s, e)
	}
	for _, role := range []string{"work", "comm"} {
		status := f.step("zone-status", zoneInput{Op: "zone-status", Zone: role})
		if status["zone"] != role || status["state"] != "running" || status["linked"] != true || status["station_mode"] != "multi" {
			t.Fatal(status)
		}
		pending := f.private("forward", "question-"+role, "测试"+role)["id"].(string)
		stopped := f.step("zone-stopped", zoneInput{Op: "zone-stop", Zone: role})
		if stopped["state"] != "stopped" || stopped["linked"] != false || stopped["id"] != status["id"] {
			t.Fatal(stopped)
		}
		f.private("drop", "blocked-"+role, "停机")
		f.refuse(zoneInput{Op: "act", ID: pending, Answer: "停机"})
		f.status(1)
		ready := f.step("zone-started", zoneInput{Op: "zone-start", Zone: role})
		if ready["state"] != "running" || ready["linked"] != true {
			t.Fatal(ready)
		}
		f.step("completed", zoneInput{Op: "act", ID: pending, Answer: "完成"})
		v := f.step("outbox", zoneInput{Op: "peek"})
		f.step("ack", zoneInput{Op: "ack", ID: v["id"].(string)})
	}
	f.step("station-mode", zoneInput{Op: "station-mode", Mode: "single"})
	if _, e := z.manager.RouteStation(z.comm, z.work, 1); e == nil {
		t.Fatal("multi persisted")
	}
	f.step("unlinked", zoneInput{Op: "unlink"})
	f.step("zone-stopped", zoneInput{Op: "zone-stop", Zone: "comm"})
	if v := f.step("zone-started", zoneInput{Op: "zone-start", Zone: "comm"}); v["linked"] != false {
		t.Fatal("restart granted permission", v)
	}
	f.private("drop", "unpaired", "已断开")
}

func TestZonesControlRevokeAndReadd(t *testing.T) {
	f := startZoneFlow(t)
	z := f.z
	old := f.private("forward", "old", "已完成")["id"].(string)
	waiting := f.private("forward", "waiting", "待办")["id"].(string)
	group := f.group("forward", "group", "保留")["id"].(string)
	f.step("completed", zoneInput{Op: "act", ID: old, Answer: "旧回复"})
	reply := f.step("outbox", zoneInput{Op: "peek"})
	f.step("completed", zoneInput{Op: "act", ID: group, Answer: "保留回复"})
	z.offers = []zoneOffer{{work: z.work, peer: "主控", file: wxbridge.Attachment{Name: "old.txt", Data: []byte("旧文档")}, at: z.now}}
	staged := z.outbound.Check(z.now, "主控", "get", z.offers[0].file)
	if staged.Status != "queued" {
		t.Fatal(staged)
	}
	f.step("zone-stopped", zoneInput{Op: "zone-stop", Zone: "comm"})
	v := f.step("roster", controlRoster("新联系人", "张三"))
	if v["contacts"] != 1 || v["groups"] != 1 || v["discarded"] != 2 || v["removed_files"] != 1 || len(z.offers) != 0 {
		t.Fatal(v)
	}
	f.status(1)
	f.step("recovered", zoneInput{Op: "recover"})
	f.step("zone-started", zoneInput{Op: "zone-start", Zone: "comm"})
	f.private("drop", "after", "移出")
	f.step("roster", controlRoster("主控", "张三"))
	if _, ok := z.outbound.Take(z.now, "主控", staged.ID); ok {
		t.Fatal("staged copy survived revocation")
	}
	f.refuse(zoneInput{Op: "act", ID: waiting, Answer: "已撤销"})
	f.refuse(zoneInput{Op: "ack", ID: reply["id"].(string)})
	got := f.step("outbox", zoneInput{Op: "peek"})
	if got["request"] != group || got["to"] != "项目组" {
		t.Fatal(got)
	}
	f.step("ack", zoneInput{Op: "ack", ID: got["id"].(string)})
	f.refuse(zoneInput{Op: "peek"})
	if got = f.private("reply", "get", "/取 old.txt"); got["attachment"] != nil {
		t.Fatal(got)
	}
	if got = f.private("duplicate", "old", "已完成"); got["id"] != old {
		t.Fatal(got)
	}
	if got = f.private("duplicate", "waiting", "待办"); got["id"] != waiting {
		t.Fatal(got)
	}
	f.status(0)
	f.private("forward", "new", "新请求")
}

func TestZonesControlGroupMemberRevocationAndRollback(t *testing.T) {
	f := startZoneFlow(t)
	f.step("roster", controlRoster("主控", "张三", "李四"))
	old := f.group("forward", "old-group", "删除")["id"].(string)
	keep := f.message("forward", wxbridge.Event{ID: "keep-group", Title: "项目组(3)", Sender: "李四", Text: "@助手 保留", Side: "L"})["id"].(string)
	before := f.z.roster
	ambiguous, _ := json.Marshal(row{"contacts": []row{{"name": "主控"}, {"name": "主控!"}}})
	f.refuse(zoneInput{Op: "roster", Roster: ambiguous})
	current, err := f.z.manager.ControlJSON(f.z.comm)
	if err != nil || string(current) != before || f.z.roster != before || !f.z.queue.Ready(old) || f.z.queue.Ready(keep) {
		t.Fatal("partial update", err)
	}
	f.status(2)
	f.step("unlinked", zoneInput{Op: "unlink"})
	v := f.step("roster", controlRoster("主控", "李四"))
	if v["discarded"] != 1 || !f.z.queue.Ready(keep) {
		t.Fatal("other member lost", v)
	}
	f.step("linked", zoneInput{Op: "link"})
	f.group("drop", "denied", "撤权")
	f.refuse(zoneInput{Op: "act", ID: old, Answer: "迟到"})
	f.step("completed", zoneInput{Op: "act", ID: keep, Answer: "正常"})
	got := f.step("outbox", zoneInput{Op: "peek"})
	if got["request"] != keep || got["parts"].([]string)[0] != "李四：正常" {
		t.Fatal(got)
	}
}

package main

import (
	"reflect"
	"testing"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

func refreshChats(f *collectionFlow, channels string, want int, failed ...string) {
	f.t.Helper()
	payload := ""
	if channels != "" {
		q := row{"hostLimits": "COMM=" + channels + "\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n"}
		if len(failed) > 0 {
			q["commWriteFailed"] = failed
		}
		payload = string(nativeJSON(q))
	}
	r := retireAdmin(f, true, payload, "fw-compat")
	if got := r["data"].(workspace.FWCompatReport).CommControl; got != want {
		f.t.Fatalf("COMM=%q got %d refreshed contact files, want %d", channels, got, want)
	}
}

func hostGroupMessage(id string) zoneInput {
	return zoneInput{Op: "message", Message: &wxbridge.Event{
		ID: id, Title: "项目组(3)", Side: "L", Sender: "张三", Text: "@助手 群任务",
	}}
}

func TestHostContactsRefresh(t *testing.T) {
	f := collectionStart(t, false)
	saved, _ := f.z.manager.Get("ws02")
	before := f.z.roster
	a := f.send(assistMessage("private", "私聊任务"), "forward")["id"].(string)
	b := f.send(hostGroupMessage("public"), "forward")["id"].(string)
	refreshChats(f, "group", 1)
	after, _ := f.z.manager.Get("ws02")
	if !reflect.DeepEqual(saved.Contacts, after.Contacts) || !reflect.DeepEqual(saved.Groups, after.Groups) ||
		f.z.wechat.PrimaryContact() != "" || f.z.turns[a] != nil || f.z.turns[b] == nil || !f.z.queue.Ready(b) {
		t.Fatal("lost stored contacts or discarded another channel")
	}
	f.reject(zoneInput{Op: "act", ID: a, Answer: "过时"})
	f.send(assistMessage("blocked", "/状态"), "drop")
	if r := f.tick(bridgeTickInput{ElapsedMS: 30_000}); r["result"] != "reload" || r["exit_code"] != 4 {
		t.Fatal("first poll did not observe the installation", r)
	}
	if r := f.tick(bridgeTickInput{}); r["result"] != "running" {
		t.Fatal(r)
	}
	n := len(f.z.history.Events)
	refreshChats(f, "group", 0)
	if n != len(f.z.history.Events) {
		t.Fatal("unchanged installation recorded a new command")
	}
	if r := f.tick(bridgeTickInput{ElapsedMS: 30_000}); r["result"] == "reload" {
		t.Fatal("unchanged file restarted the bridge")
	}
	f.restart()
	if f.z.turns[a] != nil || !f.z.queue.Ready(b) || f.z.hostContactsPending() {
		t.Fatal("wrong owner after replay")
	}
	refreshChats(f, "private", 1)
	if f.z.turns[b] != nil || f.z.wechat.PrimaryContact() != "主控" {
		t.Fatal("group revocation did not preserve the private roster")
	}
	f.send(hostGroupMessage("disabled"), "drop")
	f.send(assistMessage("retained", "私聊保留"), "forward")
	refreshChats(f, "private,group", 1)
	if f.z.roster != before || len(f.z.turns) != 1 {
		t.Fatal("reactivation changed the original roster or resurrected discarded tasks")
	}
	f.restart()
}

func TestHostContactsNoPeers(t *testing.T) {
	for _, withProbe := range []bool{false, true} {
		f := collectionStart(t, false)
		if withProbe {
			f.tick(bridgeTickInput{Connection: &bridgeConnectionInput{Environments: []string{"ws01"}}})
		}
		refreshChats(f, "off", 1)
		if f.z.ingressReady() || len(f.z.wechat.ChatState()) != 0 || f.z.wechat.PrimaryContact() != "" {
			t.Fatal("disabled host exposed a fallback contact")
		}
		f.send(assistMessage("disabled", "/继续"), "drop")
		if r := f.tick(bridgeTickInput{ElapsedMS: 30_000}); r["result"] != "reload" || r["exit_code"] != 4 {
			t.Fatal(r)
		}
		for _, delay := range []int{0, 5000, 30_000} {
			r := f.tick(bridgeTickInput{ElapsedMS: delay})
			if r["state"] != "not-ready" || r["why"] != "no-peers" || r["exit_code"] != 0 {
				t.Fatal("idle bridge entered a reload loop", r)
			}
		}
		f.restart()
		refreshChats(f, "private,group", 1)
		if r := f.tick(bridgeTickInput{ElapsedMS: 5000}); r["result"] != "reload" || r["exit_code"] != 4 {
			t.Fatal("idle bridge missed a new roster", r)
		}
		if r := f.tick(bridgeTickInput{}); r["result"] != "running" {
			t.Fatal("bridge did not return to running", r)
		}
		f.send(assistMessage("resumed", "恢复"), "forward")
		f.restart()
	}
}

func TestHostContactsWriteRetry(t *testing.T) {
	f := collectionStart(t, false)
	f.tick(bridgeTickInput{})
	before := f.z.roster
	refreshChats(f, "group", 0, "ws02")
	if !f.z.hostContactsPending() || f.z.roster != before {
		t.Fatal("failed write applied")
	}
	f.send(assistMessage("blocked", "/暂停"), "drop")
	f.send(assistMessage("stale", "/取 旧文件.txt"), "drop")
	group := f.send(hostGroupMessage("available"), "forward")["id"].(string)
	if r := f.tick(bridgeTickInput{ElapsedMS: 30_000}); r["result"] == "reload" || f.z.roster != before {
		t.Fatal("unwritten contacts file was reloaded", r)
	}
	f.restart()
	if !f.z.hostContactsPending() || f.z.roster != before {
		t.Fatal("forgot failed file on restart")
	}
	refreshChats(f, "", 1)
	if f.z.hostContactsPending() || f.z.roster == before || !f.z.queue.Ready(group) {
		t.Fatal("retry did not preserve the allowed group")
	}
	if r := f.tick(bridgeTickInput{ElapsedMS: 30_000}); r["result"] != "reload" || r["exit_code"] != 4 {
		t.Fatal("retried file did not reload", r)
	}
	refreshChats(f, "private,group", 0, "ws02")
	f.send(assistMessage("still-hidden", "/状态"), "drop")
	refreshChats(f, "group", 0)
	if f.z.hostContactsPending() {
		t.Fatal("returning to the on-disk profile scheduled a redundant write")
	}
	f.restart()
}

func TestHostContactsStoppedArea(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"工作甲"}`, "ws01")
	f.create(`{"name":"通讯甲","role":"comm","target":"ws01"}`, "ws02")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	failRosterSwitch(f, "ws02", "on")
	refreshChats(f, "group", 1, "ws02")
	if f.z.comm != "ws04" || f.z.wechat.PrimaryContact() != "" || f.z.routes["ws02"].wechat.PrimaryContact() == "" {
		t.Fatal("wrong area selected or wrong file updated")
	}
	f.restart()
	refreshChats(f, "", 1)
	if f.z.comm != "ws04" || f.z.routes["ws02"].wechat.PrimaryContact() != "" ||
		!f.z.manager.HasPendingComponents() || f.z.manager.BridgeEnabled("ws02") {
		t.Fatal("periodic roster update resolved an unrelated switch")
	}
	refreshChats(f, "private,group", 2)
	if r, _ := f.z.manager.Get("ws02"); r.State != "stopped" {
		t.Fatal("refresh started a stopped area")
	}
	f.restart()
}

func TestHostContactsOperatorRetry(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(assistMessage("pending", "私聊请求"), "forward")["id"].(string)
	refreshChats(f, "group", 0, "ws02")
	r := f.send(controlRoster("主控", "张三"), "roster")
	if r["discarded"] != 1 || f.z.turns[id] != nil || f.z.hostContactsPending() {
		t.Fatal("explicit roster write missed a withdrawn grant", r)
	}
	refreshChats(f, "", 0)
	refreshChats(f, "private,group", 1)
	f.reject(zoneInput{Op: "act", ID: id, Answer: "迟到"})
	f.restart()
}

func TestHostContactsWithdrawal(t *testing.T) {
	f := collectionStart(t, false)
	z := f.z
	id := f.send(assistMessage("offered", "待发文件"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: "准备完成"}, "completed")
	reply := f.send(zoneInput{Op: "peek"}, "outbox")
	z.offers = []zoneOffer{{work: z.work, peer: "主控", file: wxbridge.Attachment{Name: "old.txt", Data: []byte("旧文档")}, at: z.now}}
	staged := z.outbound.Check(z.now, "主控", "get", z.offers[0].file)
	if staged.Status != "queued" {
		t.Fatal(staged)
	}
	refreshChats(f, "group", 1)
	refreshChats(f, "private,group", 1)
	if _, ok := z.outbound.Take(z.now, "主控", staged.ID); ok || len(z.offers) != 0 {
		t.Fatal("reactivation resurrected a prior file")
	}
	f.reject(zoneInput{Op: "ack", ID: reply["id"].(string)})
	f.reject(zoneInput{Op: "peek"})
}

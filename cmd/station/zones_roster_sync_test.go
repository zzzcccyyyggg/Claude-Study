package main

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func failRosterSwitch(f *collectionFlow, id, option string) {
	f.t.Helper()
	r := retireAdmin(f, false, `{"fail":"sync-control"}`, "set-component", id, "wxbridge", option)
	if r["step"] != "微信桥开关" || r["code"] != 6 || r["changed"] != true ||
		!f.z.manager.HasPendingComponents() || f.z.manager.BridgeEnabled(id) {
		f.t.Fatal(r)
	}
}

func TestRosterSyncChangedAndRestored(t *testing.T) {
	f := collectionStart(t, false)
	retireAdmin(f, true, "", "set-component", "ws02", "wxbridge", "off")
	failRosterSwitch(f, "ws02", "on")
	if r := f.send(assistMessage("blocked", "/状态"), "drop"); r["reason"] != "unavailable" {
		t.Fatal(r)
	}
	f.restart()
	if _, err := f.z.hostFiles(false); err == nil {
		t.Fatal("plain directory lost an unresolved switch")
	}
	f = hostCycle(t, f, true)
	retireAdmin(f, true, string(turnsRoster("乙方").Roster), "set-contacts", "ws02")
	if f.z.manager.HasPendingComponents() || !f.z.ingressReady() {
		t.Fatal("roster save did not reconcile bridge switch")
	}
	f.send(assistMessage("revoked", "/状态"), "drop")
	r := f.send(commandPeer("enabled", "乙方", "/状态"), "reply")
	if r["to"] != "乙方" {
		t.Fatal(r)
	}
	f.restart()
	f = hostCycle(t, f, false)
	confirmTextReply(f, r)
	f.restart()
	confirmTextReply(f, f.send(commandPeer("again", "乙方", "/状态"), "reply"))
}

func TestRosterSyncEquivalentAndRollback(t *testing.T) {
	f := collectionStart(t, false)
	f.send(controlRoster("主控"), "roster")
	nativeConnection(f, aliasTable, "")
	selectReply := f.send(assistMessage("select", "/新 analyst"), "reply")
	modelReply := f.send(assistMessage("override", "/模型 temporary ultra"), "reply")
	follow := wxbridge.ModelChoice{Agent: "codex", Model: "temporary", Effort: "ultra"}
	failRosterSwitch(f, "ws02", "on")
	// Test both schema rejection and ambiguity detected only by the bridge.
	for _, bad := range []zoneInput{turnsRoster("主控", "主控"), turnsRoster("主控", "主控!")} {
		n := len(f.z.history.Events)
		f.reject(bad)
		if !f.z.manager.HasPendingComponents() || f.z.ingressReady() || len(f.z.history.Events) != n {
			t.Fatal("a rejected roster resolved an outstanding switch")
		}
		checkRosterSelection(f, "Analyst", follow)
	}
	f.restart()
	f.panel("POST", "/ws02/contacts", `{"contacts":[{"name":"主控","agent":"claude"}],"groups":[]}`, 200)
	if f.z.manager.HasPendingComponents() || !f.z.ingressReady() {
		t.Fatal("unchanged roster skipped sync-control")
	}
	checkRosterSelection(f, "Analyst", follow)
	f.restart()
	checkRosterSelection(f, "Analyst", follow)
	confirmTextReply(f, selectReply)
	confirmTextReply(f, modelReply)
	confirmTextReply(f, f.send(assistMessage("online", "/模型"), "reply"))
}

func TestRosterSyncOffAndIndependentComponents(t *testing.T) {
	f := collectionStart(t, false)
	failRosterSwitch(f, "ws02", "off")
	f.send(turnsRoster("主控"), "roster")
	if f.z.manager.HasPendingComponents() || f.z.ingressReady() {
		t.Fatal("a roster write enabled a disabled bridge")
	}
	f = hostCycle(t, f, false)
	f.send(assistMessage("off", "/状态"), "drop")
	retireAdmin(f, false, `{"fail":"start:desktop"}`, "set-component", "ws02", "desktop", "on")
	retireAdmin(f, false, `{"fail":"start:files"}`, "set-component", "ws01", "files", "on")
	failRosterSwitch(f, "ws02", "on")
	f.send(turnsRoster("主控"), "roster")
	f.restart()
	if !f.z.manager.HasPendingComponents() || f.z.ingressReady() || f.z.manager.AuthorizeFiles("ws02", "ws01") == nil {
		t.Fatal("bridge sync resolved another component failure")
	}
	retireAdmin(f, true, "", "set-component", "ws02", "desktop", "on")
	if !f.z.ingressReady() || !f.z.manager.HasPendingComponents() || f.z.manager.AuthorizeFiles("ws02", "ws01") == nil {
		t.Fatal("desktop retry changed the file channel or missed bridge recovery")
	}
	retireAdmin(f, true, "", "set-component", "ws01", "files", "on")
	if f.z.manager.HasPendingComponents() || f.z.manager.AuthorizeFiles("ws02", "ws01") != nil {
		t.Fatal("pending state survived all three recoveries")
	}
}

func TestRosterSyncInactiveRoute(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"工作甲"}`, "ws01")
	f.create(`{"name":"通讯甲","role":"comm","target":"ws01"}`, "ws02")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	failRosterSwitch(f, "ws02", "on")
	failRosterSwitch(f, "ws04", "on")
	f.panel("POST", "/ws02/contacts", `{"contacts":[{"name":"甲"}]}`, 200)
	f.restart()
	if f.z.comm != "ws04" || f.z.ingressReady() || !f.z.manager.HasPendingComponents() ||
		!f.z.manager.BridgeEnabled("ws02") || f.z.manager.BridgeEnabled("ws04") {
		t.Fatal("synchronizing the stopped route affected the selected route")
	}
	f.send(controlRoster("主控"), "roster")
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	if f.z.manager.HasPendingComponents() || f.z.ingressReady() {
		t.Fatal("synchronization started a stopped communication workspace")
	}
	f.send(commandPeer("stopped", "甲", "/状态"), "drop")
}

func TestRosterSyncBeforeFirstStart(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"工作区"}`, "ws01")
	retireAdmin(f, true, `{"role":"comm","target":"ws01"}`, "allocate")
	retireAdmin(f, true, "", "provision", "ws02")
	if f.z.routes["ws02"] != nil {
		t.Fatal("unexpected bridge before first start")
	}
	failRosterSwitch(f, "ws02", "on")
	retireAdmin(f, false, `{"contacts":[]}`, "set-contacts", "ws02")
	if !f.z.manager.HasPendingComponents() {
		t.Fatal("invalid roster cleared the switch")
	}
	retireAdmin(f, true, string(controlRoster("主控").Roster), "set-contacts", "ws02")
	f.restart()
	if f.z.manager.HasPendingComponents() || f.z.routes["ws02"] != nil || f.z.wechat != nil {
		t.Fatal("sync lost the receipt or started an inactive route")
	}
	retireAdmin(f, true, "", "setup", "ws02")
	retireAdmin(f, true, "", "start", "ws02")
	failRosterSwitch(f, "ws02", "on")
	f.send(controlRoster("主控"), "roster")
	if f.z.manager.HasPendingComponents() || !f.z.manager.BridgeEnabled("ws02") ||
		f.z.ingressReady() || f.z.manager.Authorize("ws02", "ws01") == nil {
		t.Fatal("bridge recovery must not grant workspace access")
	}
	f.send(assistMessage("unlinked", "/状态"), "drop")
	f.panel("POST", "/ws02/orcalink", `{"on":true}`, 200)
	confirmTextReply(f, f.send(assistMessage("linked", "/状态"), "reply"))
}

func TestRosterSyncRevision25(t *testing.T) {
	// These synthetic -offline-zones-log receipts come from the v25 binary.
	// In particular the last command still saw an unavailable bridge.
	save := zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"set-contacts", "ws02"}, Payload: turnsRoster("主控", "乙方").Roster}}
	samples := []struct {
		q    zoneInput
		hash string
	}{
		{zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"set-component", "ws02", "wxbridge", "off"}}}, "638a4053160a5aa283e60ec8ba55b9a0765e48ca42640abb4225d69336a94c1d"},
		{zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"set-component", "ws02", "wxbridge", "on"}, Payload: []byte(`{"fail":"sync-control"}`)}}, "ae42ccc503f61ace9a536bcc684e70a63433c52b5951693419ddd9608ff6e0f5"},
		{save, "6ff363a894d49f5f33d36d6ec84292816853f9098d504426c271ad59124e5c92"},
		{commandPeer("third", "乙方", "/状态"), "20941b7a79fa8b979376cd5594433deb66e8926d8fe11e02ee711561c17c799a"},
	}
	h := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC()}
	for _, s := range samples {
		digest, err := hex.DecodeString(s.hash)
		if err != nil || len(digest) != 32 {
			t.Fatal("invalid legacy receipt")
		}
		h.Events = append(h.Events, zoneRecord{Revision: 25, Dispatch: true, Request: s.q, Result: [32]byte(digest)})
	}
	before := nativeJSON(h.Events)
	f, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	if f.z.legacyV25 || !f.z.manager.HasPendingComponents() || f.z.ingressReady() {
		t.Fatal("legacy replay unblocked the bridge or kept the compatibility flag")
	}
	if r := f.send(save, "admin"); r["ok"] != true || f.z.manager.HasPendingComponents() || !f.z.ingressReady() {
		t.Fatal(r)
	}
	reply := f.send(commandPeer("current", "乙方", "/状态"), "reply")
	f.restart()
	if !bytes.Equal(before, nativeJSON(f.z.history.Events[:len(samples)])) || f.z.history.Events[len(samples)].Revision < 26 {
		t.Fatal("mixed history changed v25 receipts")
	}
	confirmTextReply(f, reply)
}

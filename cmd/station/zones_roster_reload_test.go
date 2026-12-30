package main

import (
	"encoding/json"
	"testing"

	"wscompute/wxbridge"
)

func checkRosterSelection(f *collectionFlow, current string, choice wxbridge.ModelChoice) {
	f.t.Helper()
	if r, ok := f.z.wechat.SavedRoute("主控", false); !ok || r.Default != "Writer" || r.Current != current {
		f.t.Fatal("unexpected route", r)
	}
	if model, ok := f.z.wechat.ModelFor("主控", ""); !ok || model != choice {
		f.t.Fatal("unexpected model", model)
	}
}

func TestZoneRosterReloadEquivalentAndChanged(t *testing.T) {
	f := collectionStart(t, false)
	f.send(controlRoster("主控"), "roster")
	nativeConnection(f, aliasTable, "")
	f.send(assistMessage("select", "/新 analyst"), "reply")
	f.send(assistMessage("override", "/模型 temporary ultra"), "reply")
	override := wxbridge.ModelChoice{Agent: "codex", Model: "temporary", Effort: "ultra"}
	checkRosterSelection(f, "Analyst", override)

	// The panel emits an explicit default agent and omits empty groups.
	f.panel("POST", "/ws02/contacts", `{"groups":[],"contacts":[{"agent":"claude","name":"主控","model":null}]}`, 200)
	if r := f.send(controlRoster("主控"), "roster"); r["discarded"] != 0 || r["removed_files"] != 0 {
		t.Fatal(r)
	}
	if r := f.tick(bridgeTickInput{ElapsedMS: 30_000}); r["result"] != "running" {
		t.Fatal(r)
	}
	checkRosterSelection(f, "Analyst", override)
	f.reject(zoneInput{Op: "roster", Roster: json.RawMessage(`{"contacts":[{"name":"主控"},{"name":"主控!"}]}`)})
	checkRosterSelection(f, "Analyst", override)
	f.restart()
	checkRosterSelection(f, "Analyst", override)

	// The first private slot stays with 主控 even when another contact
	// becomes the primary recipient of group confirmations.
	f.panel("POST", "/ws02/contacts", `{
		"contacts":[{"name":"乙"},{"name":"主控"}],
		"groups":[{"name":"项目组","self":"助手","members":["张三"],"agent":"codex"}]
	}`, 200)
	if r := f.tick(bridgeTickInput{ElapsedMS: 30_000}); r["result"] != "reload" || r["exit_code"] != 4 {
		t.Fatal(r)
	}
	if r := f.tick(bridgeTickInput{}); r["result"] != "running" {
		t.Fatal(r)
	}
	f.restart()
	base := wxbridge.ModelChoice{Agent: "codex"}
	checkRosterSelection(f, "Analyst", base)
	checkRosterSelection(hostCycle(t, f, false), "Analyst", base)
	checkRosterSelection(nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f))), "Analyst", base)
	if r := aliasRound(f, "retained", "继续核对"); r["choice"] != base {
		t.Fatal(r)
	}
}

func TestZoneRosterReloadStoredProfile(t *testing.T) {
	f := newInflightFixture(t)
	save := func(model string) {
		t.Helper()
		payload := nativeJSON(row{"contacts": []row{{"name": "主控", "agent": "codex", "model": model, "effort": "high"}}})
		r := f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"set-contacts", "ws02"}, Payload: payload}}, "admin")
		if r["ok"] != true {
			t.Fatal(r)
		}
	}
	check := func(model, effort string) {
		t.Helper()
		if m, ok := f.z.wechat.ModelFor("主控", ""); !ok || m != (wxbridge.ModelChoice{Agent: "codex", Model: model, Effort: effort}) {
			t.Fatal(m)
		}
	}
	save("first")
	f.send(assistMessage("model", "/模型 temporary ultra"), "reply")
	save("first")
	check("temporary", "ultra")
	f.reopen(true)
	check("first", "high")
	f.send(assistMessage("another", "/模型 other low"), "reply")
	save("second")
	check("second", "high")
	n := len(f.z.history.Events)
	f.reopen(true)
	check("second", "high")
	if len(f.z.history.Events) != n {
		t.Fatal("unnecessary recovery after a genuine roster reload")
	}
}

func TestZoneRosterReloadRevokedWhileStopped(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, aliasTable, "")
	a := f.send(assistMessage("active", "@Analyst 任务"), "forward")
	q := assistMessage("ocr", "")
	q.Message.OCR = "等确认"
	if r := f.send(q, "reply"); r["reason"] != "pending" {
		t.Fatal(r)
	}
	f.send(zoneInput{Op: "zone-stop", Zone: "comm"}, "zone-stopped")
	if r := f.send(controlRoster("主控", "张三"), "roster"); r["discarded"] != 0 {
		t.Fatal(r)
	}
	if r := f.send(controlRoster("乙"), "roster"); r["discarded"] != 1 {
		t.Fatal(r)
	}
	f.send(controlRoster("主控"), "roster")
	f.restart()
	f.send(zoneInput{Op: "zone-start", Zone: "comm"}, "zone-started")
	f.reject(assistCommand(a["id"].(string), "过期"))
	f.send(assistMessage("confirm", "/确认"), "reply")
	f.status("ws01", "ws02", 0, true)
	checkRosterSelection(f, "Writer", wxbridge.ModelChoice{Agent: "claude"})
}

func TestZoneRosterReloadRevision14(t *testing.T) {
	f := collectionStart(t, false)
	f.z.legacyMode = true
	nativeConnection(f, aliasTable, "")
	f.send(assistMessage("old-select", "/新 analyst"), "reply")
	f.send(assistMessage("old-model", "/模型 old ultra"), "reply")
	save := controlRoster("主控", "张三")
	f.send(save, "roster")
	checkRosterSelection(f, "Writer", wxbridge.ModelChoice{Agent: "claude"})
	// This recorded reply depends on the old selection after saving.
	f.send(assistMessage("old-query", "/模型"), "reply")
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 14
	}
	f.restart()
	checkRosterSelection(f, "Writer", wxbridge.ModelChoice{Agent: "claude"})
	f.send(assistMessage("new-select", "/新 analyst"), "reply")
	f.send(assistMessage("new-model", "/模型 next ultra"), "reply")
	f.send(save, "roster")
	f.restart()
	checkRosterSelection(f, "Analyst", wxbridge.ModelChoice{Agent: "codex", Model: "next", Effort: "ultra"})
}

func TestZoneRosterReloadNoGroupMigration(t *testing.T) {
	f := collectionStart(t, false)
	f.send(controlRoster("主控"), "roster")
	nativeConnection(f, aliasTable, "")
	f.send(assistMessage("chosen", "/新 analyst"), "reply")
	before, err := f.z.manager.ControlJSON("ws02")
	if err != nil {
		t.Fatal(err)
	}
	for _, backup := range []bool{false, true} {
		g := hostCycle(t, f, backup)
		after, err := g.z.manager.ControlJSON("ws02")
		if err != nil || string(before) != string(after) {
			t.Fatal("contacts.json changed", err)
		}
		rec, ok := g.z.manager.Get("ws02")
		if !ok || len(rec.Groups) != 0 {
			t.Fatal("unexpected group restored")
		}
		checkRosterSelection(g, "Analyst", wxbridge.ModelChoice{Agent: "codex"})
		g.send(controlRoster("主控"), "roster")
		checkRosterSelection(g, "Analyst", wxbridge.ModelChoice{Agent: "codex"})
	}
}

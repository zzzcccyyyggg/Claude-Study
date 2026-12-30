package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"wscompute/workspace"
)

func newPairFlow(t *testing.T, fixture *pairFixture) *collectionFlow {
	t.Helper()
	f := collectionStart(t, true)
	f.create(`{"name":"工作"}`, "ws01")
	r := f.send(zoneInput{Op: "panel-api", API: &panelRequest{Method: "POST", Path: "/api/workspaces",
		Body: json.RawMessage(`{"name":"通讯","role":"comm","target":"ws01"}`)}, Pair: fixture}, "panel-api")
	if r["status"] != 202 || r["data"].(row)["state"] != "running" {
		t.Fatal(r)
	}
	return f
}

func pairingState(f *collectionFlow) row {
	f.t.Helper()
	before := len(f.z.history.Events)
	r := f.send(zoneInput{Op: "pair-status", ID: "ws02"}, "pair-status")
	if len(f.z.history.Events) != before {
		f.t.Fatal("polling wrote to history")
	}
	return r
}
func elapsePair(f *collectionFlow, seconds int) {
	f.t.Helper()
	f.send(zoneInput{Op: "advance", Seconds: seconds}, "flushed")
}

func TestPairCreateRetryAndWarmResume(t *testing.T) {
	f := newPairFlow(t, &pairFixture{Results: []string{"retry", "retry", "ok"}})
	if p := pairingState(f); p["create_attempts"] != 1 || p["retry_ms"] != int64(10000) || p["busy"] != true || p["paired"] != false {
		t.Fatal(p)
	}
	before := len(f.z.history.Events)
	if v := f.panel("POST", "/ws02/stop", "", 409); v["code"] != "BUSY" || len(f.z.history.Events) != before {
		t.Fatal(v)
	}
	elapsePair(f, 9)
	f.restart()
	if p := pairingState(f); p["retry_ms"] != int64(1000) {
		t.Fatal(p)
	}
	elapsePair(f, 1)
	if p := pairingState(f); p["create_attempts"] != 2 || p["busy"] != true {
		t.Fatal(p)
	}
	elapsePair(f, 10)
	f.restart()
	if p := pairingState(f); p["create_attempts"] != 3 || p["busy"] != false || p["paired"] != true || p["heal_attempts"] != 0 {
		t.Fatal(p)
	}
	if s := f.send(zoneInput{Op: "status"}, "status"); s["linked"] != true || s["files"] != false {
		t.Fatal(s)
	}
	f.send(collectionMsg("ready"), "forward")
}

func TestPairRetryLimitAndHealCooldown(t *testing.T) {
	results := append(slices.Repeat([]string{"retry"}, 13), "ok")
	f := newPairFlow(t, &pairFixture{Results: results})
	elapsePair(f, 60)
	if p := pairingState(f); p["create_attempts"] != 7 || p["heal_attempts"] != 0 || p["busy"] != true {
		t.Fatal(p)
	}
	elapsePair(f, 50)
	if p := pairingState(f); p["create_attempts"] != 12 || p["busy"] != false || p["heal_attempts"] != 0 {
		t.Fatal(p)
	}
	elapsePair(f, 10)
	if p := pairingState(f); p["heal_attempts"] != 1 || p["cooldown_ms"] != int64(300000) || p["paired"] != false {
		t.Fatal(p)
	}
	elapsePair(f, 299)
	f.restart()
	if p := pairingState(f); p["cooldown_ms"] != int64(1000) || p["heal_attempts"] != 1 {
		t.Fatal(p)
	}
	elapsePair(f, 1)
	if p := pairingState(f); p["heal_attempts"] != 2 || p["paired"] != true {
		t.Fatal(p)
	}
	elapsePair(f, 3600)
	if p := pairingState(f); p["heal_attempts"] != 2 {
		t.Fatal(p)
	}
}

func TestPairStopsBusyAndRevocation(t *testing.T) {
	f := newPairFlow(t, &pairFixture{Results: []string{"stopped"}})
	if p := pairingState(f); p["create_attempts"] != 1 || p["last"] != "stopped" || p["busy"] != false {
		t.Fatal(p)
	}
	f.send(zoneInput{Op: "pair-fixture", ID: "ws02", Pair: &pairFixture{Results: []string{"retry", "ok"}, BusySeconds: 61}}, "pair-fixture")
	elapsePair(f, 60)
	if p := pairingState(f); p["heal_attempts"] != 0 {
		t.Fatal(p)
	}
	elapsePair(f, 60)
	if p := pairingState(f); p["heal_attempts"] != 1 || p["last"] != "retry" {
		t.Fatal(p)
	}
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	elapsePair(f, 3600)
	f.restart()
	if p := pairingState(f); p["enabled"] != false || p["paired"] != false || p["heal_attempts"] != 0 {
		t.Fatal(p)
	}
	f.reject(zoneInput{Op: "pair-fixture", ID: "ws02", Pair: &pairFixture{Results: []string{"ok"}}})
	f = newPairFlow(t, &pairFixture{Results: []string{"retry", "ok"}})
	f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"orcalink", "remove", "ws02"}}}, "admin")
	elapsePair(f, 600)
	if p := pairingState(f); p["enabled"] != false || p["paired"] != false || p["busy"] != false {
		t.Fatal(p)
	}
}

func TestPairSkipWhenStoppedOrResidualAndHealOtherRoute(t *testing.T) {
	f := newPairFlow(t, &pairFixture{Results: []string{"retry"}})
	f.panel("POST", "/ws01/stop", "", 200)
	elapsePair(f, 60)
	if p := pairingState(f); p["last"] != "stopped" || p["create_attempts"] != 2 || p["heal_attempts"] != 0 {
		t.Fatal(p)
	}
	f.panel("POST", "/ws01/start", "", 200)
	if _, err := f.z.manager.Observe("ws01", workspace.Observation{}); err != nil {
		t.Fatal(err)
	}
	elapsePair(f, 60)
	if p := pairingState(f); p["paired"] != false || p["last"] != "retry" {
		t.Fatal(p)
	}
	if _, err := f.z.manager.Observe("ws01", workspace.Observation{ServiceRunning: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.z.manager.UpdateCapacity(4, 2, 14000); err != nil {
		t.Fatal(err)
	}
	f.create(`{"name":"乙","role":"comm","target":"ws01"}`, "ws03")
	elapsePair(f, 300)
	if f.z.comm != "ws03" || f.z.manager.Authorize("ws02", "ws01") != nil || f.z.manager.Authorize("ws03", "ws01") != nil {
		t.Fatal("scan followed active route instead of allocation")
	}
	if f.z.manager.AuthorizeFiles("ws02", "ws01") == nil {
		t.Fatal("unexpected file grant")
	}
}

func TestPairDisabledAndReusedID(t *testing.T) {
	f := newPairFlow(t, &pairFixture{AddFailed: true})
	elapsePair(f, 180)
	if p := pairingState(f); p["enabled"] != false || p["last"] != "add-failed" || p["heal_attempts"] != 0 {
		t.Fatal(p)
	}
	f = newPairFlow(t, &pairFixture{Results: []string{"retry", "ok"}})
	r := f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"destroy", "ws02", "--delete-home"}}}, "admin")
	if r["ok"] != true {
		t.Fatal(r)
	}
	f.create(`{"name":"新通讯","role":"comm","target":"ws01","orcalink":false}`, "ws02")
	elapsePair(f, 600)
	f.restart()
	if p := pairingState(f); p["enabled"] != false || p["paired"] != false || p["busy"] != false || p["create_attempts"] != 0 || p["heal_attempts"] != 0 {
		t.Fatal(p)
	}
}

func TestPairRefusesMalformedAndStaleFixture(t *testing.T) {
	f := newPairFlow(t, nil)
	for _, q := range []zoneInput{
		{Op: "pair-fixture", ID: "ws02", Pair: &pairFixture{Results: []string{"ok"}}},
		{Op: "pair-status", ID: "ws01"},
		{Op: "pair-status", ID: "ws02", Mode: "fake"},
		{Op: "status", Pair: &pairFixture{Results: []string{"ok"}}},
		{Op: "panel-api", API: &panelRequest{Method: "GET", Path: "/api/workspaces"}, Pair: &pairFixture{AddFailed: true}},
	} {
		f.reject(q)
	}
	f = newPairFlow(t, &pairFixture{Results: []string{"stopped"}})
	for _, fixture := range []*pairFixture{nil, {}, {BusySeconds: -1}, {BusySeconds: 3601}, {AddFailed: true}, {Results: slices.Repeat([]string{"ok"}, 33)}, {Results: []string{"unknown"}}} {
		f.reject(zoneInput{Op: "pair-fixture", ID: "ws02", Pair: fixture})
	}
	if p := pairingState(f); p["paired"] != false || p["busy"] != false {
		t.Fatal(p)
	}
}

func TestPairLegacyAdvanceAndNewRevision(t *testing.T) {
	f := collectionStart(t, false)
	f.z.legacyPair = true
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"orcalink", "add", "ws02"}}}, "admin")
	elapsePair(f, 600)
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 8
	}
	f.z.legacyPair = false
	old := f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte)
	if bytes.Contains(old[32:], []byte("PairRestart")) || bytes.Contains(old[32:], []byte("\"pair\":")) {
		t.Fatal("old wire format changed")
	}
	f.restart()
	got := f.send(zoneInput{Op: "checkpoint"}, "checkpoint")["snapshot"].([]byte)
	if !bytes.Equal(old, got) {
		t.Fatal("old checkpoint projection changed")
	}
	f.status("ws01", "ws02", 0, false)
	elapsePair(f, 59)
	f.status("ws01", "ws02", 0, false)
	f.send(zoneInput{Op: "bridge-tick", Tick: &bridgeTickInput{ElapsedMS: 1000}}, "bridge-tick")
	f.status("ws01", "ws02", 0, true)
	f.restart()
	f.status("ws01", "ws02", 0, true)
}

func TestPairOfflineTimeAndNoBurst(t *testing.T) {
	f := newPairFlow(t, &pairFixture{Results: []string{"retry", "ok"}})
	f.send(zoneInput{Op: "advance", Mode: "offline", Days: 1}, "advanced")
	if p := pairingState(f); p["busy"] != false || p["paired"] != false || p["scan_ms"] != int64(time.Minute/time.Millisecond) {
		t.Fatal(p)
	}
	elapsePair(f, 60)
	f.status("ws01", "ws02", 0, true)
	f.restart()
}

func TestPairRejectedLinkDoesNotBecomeGrant(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.panel("POST", "/ws01/stop", "", 200)
	f.reject(zoneInput{Op: "link"})
	f.panel("POST", "/ws01/start", "", 200)
	elapsePair(f, 600)
	f.restart()
	if p := pairingState(f); p["enabled"] != false || p["paired"] != false {
		t.Fatal(p)
	}
	if s := f.send(zoneInput{Op: "status"}, "status"); s["files"] != true || s["linked"] != false {
		t.Fatal(s)
	}
}

func TestPairColdRestartClearsCooldownOnlyAtProcessBoundary(t *testing.T) {
	f := newInflightFixture(t)
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"orcalink", "add", "ws02"}}}, "admin")
	f.send(zoneInput{Op: "pair-fixture", ID: "ws02", Pair: &pairFixture{Results: []string{"retry", "ok"}}}, "pair-fixture")
	elapsePair(f.collectionFlow, 75)
	if p := pairingState(f.collectionFlow); p["cooldown_ms"] != int64(285000) || p["paired"] != false {
		t.Fatal(p)
	}
	f.reopen(true)
	if p := pairingState(f.collectionFlow); p["cooldown_ms"] != int64(0) || p["scan_ms"] != int64(60000) || p["paired"] != false {
		t.Fatal(p)
	}
	elapsePair(f.collectionFlow, 59)
	if ev := f.z.history.Events; !ev[len(ev)-1].PairRestart {
		t.Fatal("missing restart marker")
	}
	f.status("ws01", "ws02", 0, false)
	elapsePair(f.collectionFlow, 1)
	f.status("ws01", "ws02", 0, true)
	if ev := f.z.history.Events; ev[len(ev)-1].PairRestart {
		t.Fatal("duplicate restart marker")
	}
	f.reopen(true)
	f.status("ws01", "ws02", 0, true)
}

func TestPairPortChangeScansAndPanelRevocation(t *testing.T) {
	f := collectionStart(t, false)
	change := func(port string) {
		out := f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"set-port", "ws01", port}}}, "admin")
		if out["ok"] != true {
			t.Fatal(out)
		}
	}
	change("6770")
	f.status("ws01", "ws02", 0, false)
	elapsePair(f, 60)
	f.status("ws01", "ws02", 0, true)
	change("6771")
	elapsePair(f, 299)
	f.status("ws01", "ws02", 0, false)
	f.panel("POST", "/ws02/orcalink", `{"on":false}`, 200)
	elapsePair(f, 601)
	f.restart()
	f.status("ws01", "ws02", 0, false)
	if p := pairingState(f); p["enabled"] != false || p["heal_attempts"] != 0 {
		t.Fatal(p)
	}
}

func TestPairRequiresObservedTargetOffer(t *testing.T) {
	f := newPairFlow(t, &pairFixture{Results: []string{"missing", "browser-only", "wrong-port", "ok"}})
	for i := 1; i <= 3; i++ {
		p := pairingState(f)
		if p["create_attempts"] != i || p["paired"] != false || p["last"] != "retry" {
			t.Fatal(p)
		}
		elapsePair(f, 10)
	}
	f.restart()
	f.status("ws01", "ws02", 0, true)
	if p := pairingState(f); p["create_attempts"] != 4 || p["last"] != "ok" {
		t.Fatal(p)
	}
}

func TestPairingLoopTimerAndFallback(t *testing.T) {
	f := newPairFlow(t, &pairFixture{Results: []string{
		"recent-failed", "invocation-failed", "invocation-invalid", "current-failed", "unrelated", "split", "rotated",
	}})
	for n := 1; n <= 6; n++ {
		p := pairingState(f)
		if p["create_attempts"] != n || p["paired"] != false || p["last"] != "retry" || p["retry_ms"] != int64(10000) {
			t.Fatal(p)
		}
		elapsePair(f, 10)
	}
	f.restart()
	if p := pairingState(f); p["last"] != "ok" || p["create_attempts"] != 7 || p["paired"] != true || p["heal_attempts"] != 0 {
		t.Fatal(p)
	}
	if s := f.send(zoneInput{Op: "status"}, "status"); s["linked"] != true || s["files"] != false {
		t.Fatal(s)
	}
}

func TestPairingLoopOfflineResetsHeal(t *testing.T) {
	f := newPairFlow(t, &pairFixture{Results: []string{"stopped", "invocation-invalid", "rotated"}})
	elapsePair(f, 75)
	if p := pairingState(f); p["last"] != "retry" || p["cooldown_ms"] != int64(285000) {
		t.Fatal(p)
	}
	f.send(zoneInput{Op: "advance", Mode: "offline", Days: 1}, "advanced")
	elapsePair(f, 59)
	f.restart()
	if p := pairingState(f); p["paired"] != false || p["cooldown_ms"] != int64(0) || p["scan_ms"] != int64(1000) {
		t.Fatal(p)
	}
	elapsePair(f, 1)
	if p := pairingState(f); p["paired"] != true || p["create_attempts"] != 0 || p["heal_attempts"] != 1 {
		t.Fatal(p)
	}
}

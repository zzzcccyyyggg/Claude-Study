package main

import (
	"encoding/hex"
	"slices"
	"testing"
	"time"

	"wscompute/workspace"
)

func orcaAdminRequest(raw string, argv ...string) zoneInput {
	return zoneInput{Op: "admin", Admin: &adminInput{Argv: argv, Payload: []byte(raw)}}
}

func TestOrcaLinkLegacyPortHistory(t *testing.T) {
	// These receipts come from a128e00, which checked the paired marker
	// after a failed port change without observing the running port.
	h := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC()}
	for _, entry := range []struct {
		q   zoneInput
		sum string
	}{
		{orcaAdminRequest(`{"failStep":"生成单元"}`, "set-port", "ws01", "6774"), "bc0263775e27b85228b765e0869a76f00f91c40ed4162a20870b183817a91f05"},
		{orcaAdminRequest("", "start", "ws01"), "87fad11b5ceb13981ab02a3211d43ab7003f492a1d377adeb4cdd401b5e525d8"},
		{assistMessage("test", "测试"), "b394d46515e64f9f0057084ce71056ad37a449fd3a60a31e57dc63c5634ec42a"},
	} {
		raw, e := hex.DecodeString(entry.sum)
		if e != nil || len(raw) != 32 {
			t.Fatal(e)
		}
		h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: 28, Request: entry.q, Result: [32]byte(raw)})
	}
	f, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	v := f.send(zoneInput{Op: "status"}, "status")
	if v["linked"] != false || v["pending"] != 1 || v["files"] != true || pairingState(f)["paired"] != false {
		t.Fatal(v)
	}
	f.send(assistMessage("new", "新消息"), "drop")
	f.send(zoneInput{Op: "zone-stop", Zone: "comm"}, "zone-stopped")
	f.send(zoneInput{Op: "zone-start", Zone: "comm"}, "zone-started")
	if pairingState(f)["paired"] != false {
		t.Fatal("service recovery revived the stale pairing")
	}
	f.send(orcaAdminRequest(`{"observe":true}`, "orcalink", "pair", "ws02"), "admin")
	f.restart()
	if v = f.send(zoneInput{Op: "status"}, "status"); v["linked"] != true || v["pending"] != 1 {
		t.Fatal(v)
	}
	for i, rec := range f.z.history.Events {
		if i < 3 && (rec.Revision != 28 || rec.Result != h.Events[i].Result) || i >= 3 && rec.Revision != zoneRevision {
			t.Fatal(i, rec.Revision)
		}
	}
	h.Events[2].Result[0] ^= 1
	if _, e := replayConnectionHistory(t, h); e == nil {
		t.Fatal("accepted modified old receipt")
	}
}

func TestOrcaLinkObservedReplayBoundary(t *testing.T) {
	for _, q := range []zoneInput{
		orcaAdminRequest(`{"observe":true,"fault":"inactive"}`, "orcalink", "add", "ws02"),
		orcaAdminRequest(`{"observeLinks":true}`, "set-port", "ws01", "6773"),
		orcaAdminRequest(`{"forwarderFault":"start"}`, "start", "ws02"),
		orcaAdminRequest(`{"observeLinks":true}`, "stop", "ws02"),
	} {
		f := collectionStart(t, false)
		if r := f.send(q, "admin"); r["ok"] != true {
			t.Fatal(r)
		}
		f.restart()
		h := *f.z.history
		h.Events = slices.Clone(h.Events)
		h.Events[0].Revision = 28
		if _, e := replayConnectionHistory(t, &h); e == nil {
			t.Fatal("accepted v29 input in older history", q.Admin.Argv)
		}
	}
}

func TestOrcaLinkServiceDoesNotGrant(t *testing.T) {
	f := collectionStart(t, false)
	r := f.send(orcaAdminRequest(`{"observe":true,"fault":"inactive"}`, "orcalink", "pair", "ws02"), "admin")
	if r["code"] != 3 || r["changed"] != true {
		t.Fatal(r)
	}
	f.restart()
	if !pairingState(f)["paired"].(bool) || f.z.manager.Authorize("ws02", "ws01") == nil {
		t.Fatal("inactive route was live")
	}
	f.send(assistMessage("inactive", "测试"), "drop")
	f.send(zoneInput{Op: "zone-stop", Zone: "work"}, "zone-stopped")
	f.reject(zoneInput{Op: "link"})
	f.send(zoneInput{Op: "zone-start", Zone: "work"}, "zone-started")
	f.restart()
	if pairingState(f)["forwarder"].(workspace.ForwarderState).Running {
		t.Fatal("failed shortcut started forwarder")
	}
	f.send(zoneInput{Op: "link"}, "linked")
	f.restart()
	if r = f.send(zoneInput{Op: "status"}, "status"); r["linked"] != true || r["files"] != true {
		t.Fatal(r)
	}
}

func TestOrcaLinkInterruptedRemove(t *testing.T) {
	f := collectionStart(t, false)
	r := f.send(orcaAdminRequest(`{"observe":true,"fault":"disable"}`, "orcalink", "remove", "ws02"), "admin")
	if r["changed"] != true || r["code"] != 6 {
		t.Fatal(r)
	}
	f.restart()
	s := pairingState(f)
	if s["enabled"] != false || s["paired"] != false || !s["forwarder"].(workspace.ForwarderState).Enabled {
		t.Fatal(s)
	}
	elapsePair(f, 600)
	if f.z.manager.Authorize("ws02", "ws01") == nil {
		t.Fatal("timer restored revoked route")
	}
	f.send(orcaAdminRequest("", "orcalink", "remove", "ws02"), "admin")
	f.restart()
	if s = pairingState(f); s["forwarder"] != (workspace.ForwarderState{}) {
		t.Fatal(s)
	}
}

func TestOrcaLinkTimerRequiresCurrentService(t *testing.T) {
	f := collectionStart(t, false)
	f.send(orcaAdminRequest(`{"forwarderFault":"reload"}`, "set-port", "ws01", "6773"), "admin")
	elapsePair(f, 60)
	if p := pairingState(f); p["paired"] != false || p["last"] != "retry" {
		t.Fatal(p)
	}
	f.restart()
	f.send(zoneInput{Op: "zone-stop", Zone: "comm"}, "zone-stopped")
	f.send(zoneInput{Op: "zone-start", Zone: "comm"}, "zone-started")
	elapsePair(f, 300)
	if p := pairingState(f); p["paired"] != true || !p["forwarder"].(workspace.ForwarderState).Ready(6773) {
		t.Fatal(p)
	}
	f.restart()
}

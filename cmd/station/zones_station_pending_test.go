package main

import (
	"bytes"
	"slices"
	"testing"
	"wscompute/workspace"
)

func issueFixture(f *collectionFlow, payload string) workspace.StationOfferReceipt {
	f.t.Helper()
	r := policyAdmin(f, "pair-file", "ws01", payload)
	if r["ok"] != true {
		f.t.Fatal(r)
	}
	return r["data"].(workspace.StationOfferReceipt)
}

func TestStationPendingPreflight(t *testing.T) {
	f := collectionStart(t, false)
	for _, tc := range []struct {
		op, id, raw string
		code        int
		msg         string
	}{
		{"pair-file", "ws02", `{}`, 3, "通讯区没有本地算力站"},
		{"revoke-pair", "ws08", `{"slot":0}`, 7, "编号不存在"},
		{"pair-file", "ws01", `{"host":"station.example","label":"?"}`, 2, "备注只能用中文、字母、数字、空格和 ._-"},
		{"pair-file", "ws01", `{"host":"station.example","slot":false}`, 2, "请求不合法"},
		{"revoke-pair", "ws01", `{"slot":null}`, 2, "请求不合法"},
		{"pair-file", "ws01", ``, 2, "请求不合法"},
	} {
		if r := policyAdmin(f, tc.op, tc.id, tc.raw); r["code"] != tc.code || r["message"] != tc.msg {
			t.Fatal(tc, r)
		}
	}
	if _, e := f.z.manager.LoadHostProfile([]byte("COMPUTE=task\nCOMPUTE_STATIONS=1")); e != nil {
		t.Fatal(e)
	}
	if r := policyAdmin(f, "pair-file", "ws01", `{"host":"station.example","slot":2}`); r["code"] != 3 || r["message"] != "这台服务器每套最多配 1 台算力站" {
		t.Fatal(r)
	}
	if len(f.z.history.Events) > 0 {
		t.Fatal("failed request persisted")
	}
	issueFixture(f, `{"host":"station.example"}`)
	if _, e := f.z.manager.LoadHostProfile([]byte("COMPUTE=off")); e != nil {
		t.Fatal(e)
	}
	if r := policyAdmin(f, "pair-file", "ws01", `{}`); r["code"] != 3 || r["message"] != "这台服务器安装时没有选本地算力站" {
		t.Fatal(r)
	}
	if r := policyAdmin(f, "revoke-pair", "ws01", ``); r["ok"] != true || !r["data"].(workspace.StationRevocation).Revoked {
		t.Fatal(r)
	}
}

func TestStationPendingReplayAndRevoke(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "select", Slot: 2}, "selected")
	telemetryAdmin(f, secondStationReading)
	old := issueFixture(f, `{"host":"station.example","slot":2,"days":0,"stationDays":30,"label":"设计机"}`)
	first := issueFixture(f, `{"host":"station.example"}`)
	if first.Expires != "2023-11-21T22:13:20Z" || old.Expires != "9999-12-31T23:59:59Z" || old.PairID == first.PairID {
		t.Fatal(first, old)
	}
	f.restart()
	s := telemetryAdmin(f, "")
	if !s.Waiting || s.Pending.PairID != first.PairID || !s.Stations[1].Waiting || !s.Stations[1].Paired || !s.Stations[1].Online || s.Stations[1].Label != "设计机" || s.Stations[1].Pending.PairID != old.PairID || *s.Stations[1].Pending.StationDays != 30 {
		t.Fatal(s)
	}
	next := issueFixture(f, `{"host":"station.example","slot":2,"days":1}`)
	if next.PairID == old.PairID || next.StationDays != 0 {
		t.Fatal(next)
	}
	s = telemetryAdmin(f, `{"slots":[{"slot":2,"pending":{"expires":"2023-11-14T22:13:19Z","matched":false},"body":{"online":true,"version":"0.41.1"}}]}`)
	if !s.Stations[1].Waiting || s.Stations[1].Pending.PairID != next.PairID {
		t.Fatal("stale observation replaced pending slot", s)
	}
	p := f.panel("GET", "/ws01/compute", "", 200)["data"].(row)["stations"].([]row)[1]
	if p["waiting"] != true || p["pendingExpires"] != next.Expires || p["label"] != "设计机" {
		t.Fatal(p)
	}
	f.send(zoneInput{Op: "advance", Mode: "offline", Days: 1}, "advanced")
	f.restart()
	s = telemetryAdmin(f, "")
	if !s.Waiting || s.Stations[1].Waiting || !s.Stations[1].Pending.Expired || !s.Stations[1].Online || s.Stations[1].Expired {
		t.Fatal(s)
	}
	for _, want := range []bool{true, false} {
		r := policyAdmin(f, "revoke-pair", "ws01", `{"slot":2}`)
		if r["data"] != (workspace.StationRevocation{ID: "ws01", Slot: 2, Paired: true, Revoked: want}) {
			t.Fatal(r)
		}
		f.restart()
		s = telemetryAdmin(f, "")
		if s.Pending.PairID != first.PairID || s.Stations[1].Pending != nil || s.Stations[1].Version != "0.41.1" || s.Stations[1].Label != "设计机" {
			t.Fatal(s)
		}
		if selected, e := f.z.manager.RouteStation("ws02", "ws01", 2); e != nil || selected.Slot != 2 {
			t.Fatal("replacement interrupted current route", selected, e)
		}
	}
	if r := policyAdmin(f, "revoke-pair", "ws01", ""); r["data"] != (workspace.StationRevocation{ID: "ws01", Revoked: true, Paired: true}) {
		t.Fatal(r)
	}
	f.restart()
	if s = telemetryAdmin(f, ""); s.Waiting || s.Pending != nil || !s.Online {
		t.Fatal(s)
	}
}

func TestStationPendingHostCycle(t *testing.T) {
	f := collectionStart(t, false)
	first := issueFixture(f, `{"host":"station.example","days":1}`)
	third := issueFixture(f, `{"host":"station.example","slot":3,"stationDays":2,"label":"工作机"}`)
	f.send(zoneInput{Op: "advance", Mode: "offline", Days: 1}, "advanced")
	// The serial must survive even if the latest issued offer was revoked.
	last := issueFixture(f, `{"host":"station.example","slot":2}`)
	policyAdmin(f, "revoke-pair", "ws01", `{"slot":2}`)
	tree, e := f.z.hostFiles(false)
	local := tree["study/stations/ws01.json"]
	if e != nil || !bytes.Contains(local, []byte(third.PairID)) || bytes.Contains(local, []byte("station.example")) || tree["var/lib/workspace-compute/ws01/pair.json"] != nil {
		t.Fatal(e, string(local))
	}
	for _, g := range []*collectionFlow{hostCycle(t, f, true), hostCycle(t, f, false), f} {
		s := telemetryAdmin(g, "")
		if s.Pending == nil || !s.Pending.Expired || s.Pending.PairID != first.PairID || s.Stations[2].Paired || !s.Stations[2].Waiting || s.Stations[2].Pending.PairID != third.PairID {
			t.Fatal(s)
		}
		if _, e = g.z.manager.RouteStation("ws02", "ws01", 3); e == nil {
			t.Fatal("waiting offer made an empty slot routable")
		}
		if issued := issueFixture(g, `{"host":"station.example","slot":2}`); issued.PairID <= last.PairID {
			t.Fatal("reused serial", issued)
		}
		g.send(registrationRows(workspace.Station{Slot: 1, Online: true}, workspace.Station{Slot: 2, Online: true}, workspace.Station{Slot: 3, Online: true}), "stations")
		g.restart()
		v := telemetryAdmin(g, "").Stations[2]
		if !v.Paired || v.Waiting || v.Pending != nil || v.Label != "工作机" || v.Expires == nil || *v.Expires != "2023-11-17T22:13:20Z" {
			t.Fatal(v)
		}
		g.send(zoneInput{Op: "advance", Mode: "offline", Days: 2}, "advanced")
		g.restart()
		if !telemetryAdmin(g, "").Stations[2].Expired {
			t.Fatal("new station deadline not enforced")
		}
	}
}

func TestStationPendingLegacyReplay(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "select", Slot: 2}, "selected")
	f.z.history.Events[0].Revision = 30
	f.restart()
	issueFixture(f, `{"host":"station.example"}`)
	f.restart()
	if f.z.legacyV30 || !telemetryAdmin(f, "").Waiting {
		t.Fatal("v30 prefix did not upgrade")
	}
	h := *f.z.history
	h.Events = slices.Clone(h.Events)
	h.Events[1].Revision = 30
	if _, e := replayConnectionHistory(t, &h); e == nil {
		t.Fatal("accepted pending issuance under revision 30")
	}
}

package main

import (
	"reflect"
	"slices"
	"testing"
)

func TestStationLinkGeneration(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "select", Slot: 2}, "selected")
	first := issueFixture(f, `{"host":"station.example","slot":2,"label":"甲机"}`).PairID
	event := func(id, mode string) zoneInput {
		return zoneInput{Op: "station-link", ID: "ws01", Slot: 2, PairID: id, Mode: mode}
	}
	check := func(g *collectionFlow, id, mode string) {
		t.Helper()
		r := g.send(event(id, mode), "station-link")
		want := row{"action": "station-link", "id": "ws01", "slot": 2, "online": mode == "online"}
		if !reflect.DeepEqual(r, want) {
			t.Fatal("unexpected link receipt", r)
		}
		v := telemetryAdmin(g, "")
		if !v.Online || !v.Paired || !v.Stations[1].Paired || v.Stations[1].Online != (mode == "online") {
			t.Fatal("link changed wrong station", v)
		}
	}
	f.reject(event(first, "offline"))
	serviceReceipt(f, "ws01", first, "qa-device-1", "")
	if _, e := f.z.manager.RouteStation("ws02", "ws01", 2); e == nil {
		t.Fatal("registration allowed a job before station-link")
	}
	n := len(f.z.history.Events)
	for _, change := range []func(*zoneInput){
		func(q *zoneInput) { q.ID = "ws02" }, func(q *zoneInput) { q.ID = "ws08" },
		func(q *zoneInput) { q.Slot = 0 }, func(q *zoneInput) { q.Slot = 1 }, func(q *zoneInput) { q.Slot = 4 },
		func(q *zoneInput) { q.PairID = "" }, func(q *zoneInput) { q.PairID = "bad" },
		func(q *zoneInput) { q.Mode = "" }, func(q *zoneInput) { q.Mode = "connect" },
		func(q *zoneInput) { q.Seconds = 1 }, func(q *zoneInput) { q.Op = "status" },
		func(q *zoneInput) { q.Params = []string{"unused"} },
	} {
		q := event(first, "online")
		change(&q)
		f.reject(q)
	}
	f.z.legacyV31 = true
	f.reject(event(first, "online"))
	f.z.legacyV31 = false
	if len(f.z.history.Events) != n {
		t.Fatal("invalid link persisted")
	}
	check(f, first, "online")
	if selected, e := f.z.manager.RouteStation("ws02", "ws01", 0); e != nil || selected.Slot != 2 {
		t.Fatal("lost current station or authorization", selected, e)
	}
	// A duplicate report cannot discard the last valid live measurement.
	telemetryAdmin(f, secondStationReading)
	check(f, first, "online")
	if got := telemetryAdmin(f, "").Stations[1]; got.Version != "0.41.1" || got.RTTms == nil || *got.RTTms != 12 {
		t.Fatal("duplicate link discarded the current reading", got)
	}
	f.restart()
	check(f, first, "offline")
	check(f, first, "offline")
	if got := telemetryAdmin(f, "").Stations[1]; got.Version != "" || got.RTTms != nil || got.LastXfer == nil || got.LastXfer.Bytes != 71 {
		t.Fatal("disconnect should retain only historical readings", got)
	}
	check(f, first, "online")
	next := issueFixture(f, `{"host":"station.example","slot":2,"stationDays":1,"label":"乙机"}`).PairID
	f.reject(event(next, "online"))
	check(f, first, "online")
	serviceReceipt(f, "ws01", next, "qa-device-2", "")
	f.restart()
	for _, g := range []*collectionFlow{hostCycle(t, f, false), hostCycle(t, f, true), f} {
		g.reject(event(first, "online"))
		got := telemetryAdmin(g, "").Stations[1]
		if got.Online || got.Label != "乙机" || got.LastXfer != nil {
			t.Fatal("old occupant survived replacement", got)
		}
		check(g, next, "online")
		g.reject(event(first, "offline"))
		g.restart()
		check(g, next, "offline")
		check(g, next, "online")
		g.send(zoneInput{Op: "advance", Mode: "offline", Days: 1}, "advanced")
		g.restart()
		g.reject(event(next, "online"))
		check(g, next, "offline")
		if got = telemetryAdmin(g, "").Stations[1]; !got.Expired || got.Online {
			t.Fatal("expired station rejoined", got)
		}
		if r := policyAdmin(g, "renew", "ws01", `{"slot":2,"days":0}`); r["ok"] != true {
			t.Fatal(r)
		}
		check(g, next, "online")
		if r := policyAdmin(g, "remove", "ws01", `{"slot":2}`); r["ok"] != true {
			t.Fatal(r)
		}
		g.restart()
		g.reject(event(next, "online"))
	}
	for _, corrupt := range []func(*zoneRecord){
		func(rec *zoneRecord) { rec.Revision = 31 },
		func(rec *zoneRecord) { rec.Request.PairID = next },
		func(rec *zoneRecord) { rec.Request.Slot = 1 },
		func(rec *zoneRecord) { rec.Request.Task = "unexpected" },
	} {
		h := *f.z.history
		h.Events = slices.Clone(h.Events)
		if h.Events[n].Request.Op != "station-link" {
			t.Fatal("missing durable link")
		}
		corrupt(&h.Events[n])
		if _, e := replayConnectionHistory(t, &h); e == nil {
			t.Fatal("accepted invalid link history")
		}
	}
}

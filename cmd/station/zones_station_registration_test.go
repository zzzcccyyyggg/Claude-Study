package main

import (
	"bytes"
	"reflect"
	"testing"

	"wscompute/workspace"
)

const beforeRegistration = `{"computeSeen":[{"id":"ws01","slot":3,"body":{"online":true,"last_xfer":{"kind":"put","bytes":123,"ms":3,"at":"2023-11-14T22:13:00Z"}}}]}`

func registrationRows(rows ...workspace.Station) zoneInput {
	return zoneInput{Op: "stations", ID: "ws01", Stations: &rows}
}

func TestStationRegistrationAfterPoll(t *testing.T) {
	f := collectionStart(t, false)
	telemetryAdmin(f, policyReading)
	telemetryAdmin(f, secondStationReading)
	one, two := f.z.stationSeen("ws01", 1), f.z.stationSeen("ws01", 2)
	checkPoll(f, beforeRegistration, true)
	old := f.z.stationSeen("ws01", 3)
	if one == nil || two == nil || old == nil || telemetryAdmin(f, "").Stations[2].Paired {
		t.Fatal("expected an observation before registration")
	}
	f.reject(registrationRows(workspace.Station{Slot: 3}, workspace.Station{Slot: 3}))
	if !bytes.Equal(f.z.stationSeen("ws01", 3), old) {
		t.Fatal("invalid registration consumed the observation")
	}
	f.send(registrationRows(workspace.Station{Slot: 3}, workspace.Station{Slot: 1, Online: true},
		workspace.Station{Slot: 2, Online: true}), "stations")
	for range 2 {
		r := telemetryAdmin(f, "").Stations[2]
		if !r.Paired || r.Online || r.LastOnline != "" || r.LastXfer != nil || f.z.stationSeen("ws01", 3) != nil ||
			!bytes.Equal(one, f.z.stationSeen("ws01", 1)) || !bytes.Equal(two, f.z.stationSeen("ws01", 2)) {
			t.Fatal("old station summary survived or neighboring history changed", r)
		}
		tree, err := f.z.hostFiles(false)
		if err != nil || tree[stationSeenPath("ws01", 3)] != nil || tree[stationSeenPath("ws01", 2)] == nil {
			t.Fatal("ordinary export included an obsolete station", err)
		}
		f.restart()
	}
	checkPoll(f, beforeRegistration, true)
	if !bytes.Equal(f.z.stationSeen("ws01", 3), old) {
		t.Fatal("a new reading after registration was discarded")
	}
}

func TestStationRegistrationDisconnect(t *testing.T) {
	for _, via := range []string{"admin", "panel", "inventory"} {
		t.Run(via, func(t *testing.T) {
			f := collectionStart(t, false)
			telemetryAdmin(f, policyReading)
			telemetryAdmin(f, secondStationReading)
			second := f.z.stationSeen("ws01", 2)
			switch via {
			case "admin":
				if policyAdmin(f, "remove", "ws01", `{"slot":1}`)["ok"] != true {
					t.Fatal("remove failed")
				}
			case "panel":
				f.panel("POST", "/ws01/compute/disconnect", `{"slot":1}`, 200)
			case "inventory":
				f.send(registrationRows(workspace.Station{Slot: 2, Online: true}), "stations")
			}
			if f.z.stationSeen("ws01", 1) != nil || !bytes.Equal(second, f.z.stationSeen("ws01", 2)) {
				t.Fatal("wrong station history removed")
			}
			// A late observation and an open offer on the empty slot must
			// not override the replacement's offline inventory entry.
			telemetryAdmin(f, `{"maxStations":2,"slots":[{"slot":1,"body":{"online":true,"version":"0.9.1","last_xfer":{"kind":"get","bytes":41,"ms":5,"at":"2023-11-14T22:13:00Z"}},"pending":{"matched":true,"expires":"2023-11-15T22:13:00Z"}}]}`)
			prior := f.z.stationSeen("ws01", 1)
			f.panel("POST", "/ws01/compute/mode", `{"mode":"multi"}`, 200)
			f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
			if policyAdmin(f, "stations", "ws01", `{"labels":{"1":"新电脑"}}`)["ok"] != true ||
				prior == nil || !bytes.Equal(f.z.stationSeen("ws01", 1), prior) {
				t.Fatal("policy or label change consumed a pairing")
			}
			f.send(registrationRows(workspace.Station{Slot: 1}, workspace.Station{Slot: 2, Online: true}), "stations")
			f.restart()
			v := telemetryAdmin(f, "")
			if !v.Paired || v.Online || v.Pending != nil || v.Waiting || v.Version != "" ||
				v.LastOnline != "" || v.LastXfer != nil || v.MaxStations != 2 || v.Mode != "multi" ||
				v.Stations[0].Label != "新电脑" || len(v.Set) != 0 || !bytes.Equal(second, f.z.stationSeen("ws01", 2)) {
				t.Fatal("replacement inherited an observation or changed policy", v)
			}
			p := f.panel("GET", "/ws01/compute", "", 200)["data"].(row)
			if p["online"] != false || p["lastOnline"] != nil || p["lastXfer"] != nil || p["pendingExpires"] != nil {
				t.Fatal("panel exposed the previous station", p)
			}
			f.send(registrationRows(workspace.Station{Slot: 1, Online: true}, workspace.Station{Slot: 2, Online: true}), "stations")
			if _, err := f.z.manager.RouteStation("ws02", "ws01", 1); err == nil {
				t.Fatal("replacement granted a disabled task")
			}
		})
	}
}

func TestStationRegistrationRevision(t *testing.T) {
	f := collectionStart(t, false)
	checkPoll(f, beforeRegistration, true)
	all := registrationRows(workspace.Station{Slot: 1, Online: true}, workspace.Station{Slot: 2, Online: true}, workspace.Station{Slot: 3})
	f.z.legacyV21 = true
	f.send(all, "stations")
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 21
	}
	legacy := telemetryAdmin(f, "").Stations[2]
	f.restart()
	if f.z.legacyV21 || legacy.LastXfer == nil || legacy.LastXfer.Bytes != 123 ||
		!reflect.DeepEqual(legacy, telemetryAdmin(f, "").Stations[2]) {
		t.Fatal("legacy station history changed during replay")
	}
	f.panel("POST", "/ws01/compute/disconnect", `{"slot":3}`, 200)
	checkPoll(f, beforeRegistration, true)
	f.send(all, "stations")
	f.restart()
	if s := telemetryAdmin(f, "").Stations[2]; !s.Paired || s.LastXfer != nil || s.LastOnline != "" {
		t.Fatal("current registration reused legacy history", s)
	}
}

package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"wscompute/workspace"
)

func TestComputeBadgeAggregate(t *testing.T) {
	if computeBadge(workspace.ComputeStatus{Paired: true, Online: true}) != nil {
		t.Fatal("disabled station service produced a badge")
	}
	v := workspace.ComputeStatus{Enabled: true, Paired: true, Online: true, Paused: true}
	assert := func(want row) {
		t.Helper()
		if got := computeBadge(v); !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	// A pre-list response only has top-level fields.
	assert(row{"paired": true, "waiting": false, "online": true, "paused": true})
	v.Stations = []workspace.ComputeSlot{{Slot: 1, Online: true, Waiting: true}, {Slot: 2, Waiting: true}}
	assert(row{"paired": false, "waiting": true, "online": false, "paused": false})
	v.Stations[1].Paired = true
	v.Stations[1].LastOnline = "2025-03-02T01:00:00Z"
	v.Stations[0].LastOnline = "2025-04-02T01:00:00Z"
	assert(row{"paired": true, "waiting": false, "online": false, "paused": false, "lastOnline": "2025-03-02T01:00:00Z"})
	v.Stations = append(v.Stations, workspace.ComputeSlot{Slot: 3, Paired: true})
	v.Stations[2].LastOnline = "2025-03-02T04:00:00Z"
	assert(row{"paired": true, "waiting": false, "online": false, "paused": false, "lastOnline": "2025-03-02T04:00:00Z", "pairedCount": 2, "onlineCount": 0})
	v.Stations[2].Online, v.Stations[2].Paused = true, true
	assert(row{"paired": true, "waiting": false, "online": true, "paused": true, "pairedCount": 2, "onlineCount": 1})
	v.Stations[1].Online = true
	assert(row{"paired": true, "waiting": false, "online": true, "paused": false, "pairedCount": 2, "onlineCount": 2})
}

func badgeList(f *collectionFlow) row {
	f.t.Helper()
	n := len(f.z.history.Events)
	prev := f.z.usedSlotList
	before, _ := json.Marshal(f.z.telemetry)
	items := f.panel("GET", "", "", 200)["data"].([]row)
	after, _ := json.Marshal(f.z.telemetry)
	if len(f.z.history.Events) != n || prev != f.z.usedSlotList || string(before) != string(after) {
		f.t.Fatal("reading station badge changed history or observations")
	}
	var info row
	for _, item := range items {
		if item["id"] == "ws01" {
			info, _ = item["compute"].(row)
		} else if item["compute"] != nil {
			f.t.Fatal("workstation badge in communication area")
		}
	}
	if info == nil {
		f.t.Fatal("missing workspace station badge")
	}
	return info
}

func TestComputeBadgeObservedSlots(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "select", Slot: 2}, "selected")
	telemetryAdmin(f, `{"slots":[
		{"slot":1,"unavailable":true,"seen":{"lastOnline":"2023-11-14T21:00:00Z"}},
		{"slot":2,"body":{"online":true,"paused":true,"version":"1.2.3","rtt_ms":18,"vm_web_sharing":true}},
		{"slot":3,"pending":{"expires":"2023-11-14T22:55:00Z","matched":true}}
	]}`)
	f.z.usedSlotList = false
	b := badgeList(f)
	if b["pairedCount"] != 2 || b["onlineCount"] != 1 || b["online"] != true || b["paused"] != true || b["waiting"] != false || b["lastOnline"] != nil {
		t.Fatal(b)
	}
	_, inventory, err := f.z.manager.StationInventory("ws01")
	if err != nil || !reflect.DeepEqual(b["stations"], inventory) || b["taskEnabled"] != true || b["version"] != nil || b["rttMs"] != nil || b["vmWebSharing"] != nil {
		t.Fatal(b, err)
	}
	one := f.panel("GET", "/ws01/compute", "", 200)["data"].(row)
	if one["online"] != false || one["rttMs"] != nil || one["updateVersion"] != nil || one["vmWebSharing"] != nil || one["lastOnline"] != "2023-11-14T21:00:00Z" {
		t.Fatal("badge replaced station one", one)
	}
	telemetryAdmin(f, `{"slots":[{"slot":1,"unavailable":true},{"slot":2,"unavailable":true}]}`)
	offline := badgeList(f)
	if offline["onlineCount"] != 0 || offline["lastOnline"] != "2023-11-14T22:13:20Z" || offline["paused"] != false {
		t.Fatal(offline)
	}
	f.restart()
	if !reflect.DeepEqual(badgeList(f), offline) || f.send(zoneInput{Op: "status"}, "status")["slot"] != 2 {
		t.Fatal("lost badge or selection on replay")
	}
	f.panel("POST", "/ws01/compute/disconnect", `{"slot":2}`, 200)
	single := badgeList(f)
	if single["pairedCount"] != nil || single["onlineCount"] != nil || single["lastOnline"] != "2023-11-14T21:00:00Z" {
		t.Fatal(single)
	}
}

func TestComputeBadgeWaitingDoesNotPair(t *testing.T) {
	f := collectionStart(t, false)
	f.panel("POST", "/ws01/compute/disconnect", "{}", 200)
	telemetryAdmin(f, `{"slots":[{"slot":1,"body":{"online":true}},{"slot":3,"pending":{"expires":"2023-11-14T22:13:21Z","matched":true}}]}`)
	b := badgeList(f)
	if b["paired"] != false || b["waiting"] != true || b["online"] != false || len(b["stations"].([]workspace.Station)) != 0 {
		t.Fatal(b)
	}
	if _, err := f.z.manager.RouteStation("ws02", "ws01", 1); err == nil {
		t.Fatal("observation granted a runnable station")
	}
	f.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
	if badgeList(f)["waiting"] != false {
		t.Fatal("expired offer counted")
	}
	f.panel("POST", "/ws01/stop", "", 200)
	if badgeList(f)["paired"] != false {
		t.Fatal("stopped workspace lost empty status")
	}
}

func TestComputeBadgeRevision(t *testing.T) {
	f := collectionStart(t, true)
	f.z.legacyV20 = true
	created := f.create(`{"name":"工作甲"}`, "ws01")
	if created["compute"] != nil || len(f.z.history.Events) != 1 {
		t.Fatal("changed legacy creation result")
	}
	record := &f.z.history.Events[0]
	record.Revision = 20
	old := record.Result
	f.restart()
	if f.z.legacyV20 || badgeList(f)["paired"] != false {
		t.Fatal("legacy badge mode persisted")
	}
	v := f.create(`{"name":"工作乙"}`, "ws02")
	if v["compute"].(row)["paired"] != false {
		t.Fatal(v)
	}
	f.restart()
	events := f.z.history.Events
	if events[0].Result != old || events[0].Revision != 20 || events[1].Revision != zoneRevision {
		t.Fatal("changed historical result")
	}
	events[0].Revision = zoneRevision
	if _, e := replayConnectionHistory(t, f.z.history); e == nil {
		t.Fatal("old response accepted under new projection")
	}
}

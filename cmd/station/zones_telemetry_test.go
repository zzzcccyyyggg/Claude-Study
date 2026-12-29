package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"wscompute/proto"
	"wscompute/workspace"
)

func telemetryAdmin(f *collectionFlow, payload string) workspace.ComputeStatus {
	f.t.Helper()
	r := f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"compute", "status", "ws01"}, Payload: json.RawMessage(payload)}}, "admin")
	if r["ok"] != true {
		f.t.Fatal(r)
	}
	return r["data"].(workspace.ComputeStatus)
}

func TestZoneTelemetryPanelReplay(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "select", Slot: 2}, "selected")
	if _, e := f.z.manager.RouteStation("ws02", "ws01", 2); e != nil {
		t.Fatal(e)
	}
	panel := func() row { return f.panel("GET", "/ws01/compute", "", 200)["data"].(row) }
	s := telemetryAdmin(f, `{"windowsVersion":"0.39.0","maxStations":1,"slots":[
        {"slot":1,"body":{"online":true,"version":"0.38.0","rtt_ms":30,"queue":0,"limit_mb":111,"used_mb":3,
        "vm_web_sharing":false,"vm_desktop_connected":true,"since":"2023-11-14T22:00:00Z",
        "last_xfer":{"kind":"get","bytes":17,"ms":2,"at":"2023-11-14T22:12:00Z"},
        "workload":{"max_jobs":2,"cpu_percent":50,"memory_mb":4096,"running":[{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaa","task":"自检","state":"running"}]}}},
        {"slot":2,"unavailable":true,"seen":{"lastOnline":"2023-11-14T22:00:00Z"}},
        {"slot":3,"pending":{"expires":"2023-11-14T22:13:21Z","matched":true}}
    ]}`)
	if s.Queue == nil || *s.Queue != 0 || s.UsedMB == nil || *s.UsedMB != 3 || s.LimitMB == nil || *s.LimitMB != 111 {
		t.Fatal(s)
	}
	p := panel()
	want := row{"online": true, "version": "0.38.0", "updateVersion": "0.39.0", "rttMs": int64(30), "since": "2023-11-14T22:00:00Z",
		"lastOnline": "2023-11-14T22:13:20Z", "vmWebSharing": false, "vmDesktopConnected": true, "maxStations": 1,
		"lastXfer": proto.XferStat{Kind: "get", Bytes: 17, Ms: 2, At: "2023-11-14T22:12:00Z"},
		"workload": row{"maxJobs": 2, "cpuPercent": 50, "memoryMB": 4096, "running": []proto.ActiveJob{{ID: "aaaaaaaaaaaaaaaaaaaaaaaaaa", Task: "自检", State: "running"}}}}
	for k, v := range want {
		if !reflect.DeepEqual(p[k], v) {
			t.Errorf("%s = %#v, want %#v", k, p[k], v)
		}
	}
	slots := p["stations"].([]row)
	if len(slots) != 3 || slots[0]["version"] != p["version"] || slots[1]["online"] != false || slots[1]["lastOnline"] != "2023-11-14T22:00:00Z" || slots[2]["waiting"] != true || slots[2]["pendingExpires"] != "2023-11-14T22:13:21Z" {
		t.Fatal(slots)
	}
	f.restart()
	if got := panel(); !reflect.DeepEqual(p, got) {
		t.Fatal(got)
	}
	f.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
	if got := panel()["stations"].([]row); len(got) != 2 {
		t.Fatal(got)
	}
	if _, e := f.z.manager.RouteStation("ws02", "ws01", 2); e != nil {
		t.Fatal("metadata changed route", e)
	}
	f.send(zoneInput{Op: "select", Slot: 1}, "selected")
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
	telemetryAdmin(f, `{"slots":[{"slot":1,"body":{"online":true,"version":"0.39.0"}},{"slot":2,"body":{"online":true,"version":"0.39.1"}}]}`)
	if _, e := f.z.manager.RouteStation("ws02", "ws01", 1); e == nil {
		t.Fatal("metadata granted access")
	}
	f.panel("POST", "/ws01/compute/disconnect", `{"slot":1}`, 200)
	f.restart()
	p = panel()
	if p["paired"] != false || p["version"] != nil || p["lastXfer"] != nil || p["stations"].([]row)[1]["version"] != "0.39.1" {
		t.Fatal(p)
	}
	telemetryAdmin(f, "{}")
	if p = panel(); p["stations"].([]row)[1]["version"] != nil {
		t.Fatal(p)
	}
}

func TestZoneTelemetrySeenRefresh(t *testing.T) {
	f := collectionStart(t, false)
	const unavailable = `{"slots":[{"slot":1,"unavailable":true}]}`
	const online = `{"slots":[{"slot":1,"body":{"online":true,"version":"0.39.0","rtt_ms":7}}]}`
	telemetryAdmin(f, online)
	f.send(zoneInput{Op: "advance", Seconds: 59}, "flushed")
	telemetryAdmin(f, online)
	if s := telemetryAdmin(f, unavailable); s.Online || s.RTTms != nil || s.LastOnline != "2023-11-14T22:13:20Z" {
		t.Fatal(s)
	}
	f.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
	telemetryAdmin(f, online)
	if s := telemetryAdmin(f, unavailable); s.LastOnline != "2023-11-14T22:14:20Z" {
		t.Fatal(s)
	}
	f.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
	telemetryAdmin(f, `{"slots":[{"slot":1,"body":{"online":true,"last_xfer":{"kind":"put","bytes":7,"ms":3,"at":"2023-11-14T22:14:21Z"}}}]}`)
	telemetryAdmin(f, unavailable)
	f.restart()
	if s := telemetryAdmin(f, ""); s.LastOnline != "2023-11-14T22:14:21Z" || s.LastXfer == nil || s.LastXfer.Bytes != 7 || s.Online {
		t.Fatal(s)
	}
}

package main

import (
	"bytes"
	"testing"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

const secondStationReading = `{"slots":[{"slot":2,"body":{"online":true,"version":"0.41.1","rtt_ms":12,"last_xfer":{"kind":"put","bytes":71,"ms":3,"at":"2023-11-14T22:13:00Z"}}}]}`

func TestStationSeenPartialBatch(t *testing.T) {
	f := collectionStart(t, false)
	telemetryAdmin(f, secondStationReading)
	f.send(zoneInput{Op: "advance", Seconds: 65}, "flushed")
	s := telemetryAdmin(f, policyReading)
	if s.LastXfer == nil || s.LastXfer.Bytes != 17 {
		t.Fatal(s)
	}
	rows := []workspace.Station{{Slot: 1}, {Slot: 2}}
	f.send(zoneInput{Op: "stations", ID: "ws01", Stations: &rows}, "stations")
	f.restart()
	for _, session := range []*collectionFlow{f, hostCycle(t, f, true), hostCycle(t, f, false)} {
		report := telemetryAdmin(session, "")
		if report.Online || report.LastOnline != "2023-11-14T22:14:25Z" || report.LastXfer == nil || report.LastXfer.Bytes != 17 {
			t.Fatal(report)
		}
		second := report.Stations[1]
		if second.LastOnline != "2023-11-14T22:13:20Z" || second.LastXfer == nil || second.LastXfer.Bytes != 71 || second.Online || second.Version != "" || second.RTTms != nil || len(second.Effective) != 0 {
			t.Fatal(second)
		}
		if _, err := session.z.manager.RouteStation("ws02", "ws01", 2); err == nil {
			t.Fatal("history made offline station routable")
		}
	}
}

func TestStationSeenHostProjection(t *testing.T) {
	f := collectionStart(t, false)
	telemetryAdmin(f, policyReading)
	telemetryAdmin(f, secondStationReading)
	const one = "var/lib/workspace-compute/ws01/seen.json"
	const two = "var/lib/workspace-compute/ws01/seen-2.json"
	const three = "var/lib/workspace-compute/ws01/seen-3.json"
	tree, err := f.z.hostFiles(false)
	if err != nil || tree[one] == nil || tree[two] == nil || tree[three] != nil || bytes.Contains(tree[two], []byte("online")) || bytes.Contains(tree[two], []byte("version")) {
		t.Fatal(err, string(tree[two]))
	}
	backup, err := f.z.hostFiles(true)
	if err != nil || backup[one] != nil || backup[two] != nil || backup[wxbridge.HostHistoryFile] == nil {
		t.Fatal(err)
	}
	index, err := checkHostFiles(tree)
	if err != nil {
		t.Fatal(err)
	}
	tree[three] = tree[two]
	index.Hashes[three] = digestFile(tree[three])
	tree[wxbridge.HostIndexFile] = nativeJSON(index)
	if z, err := readHostSnapshot(t.Context(), tree); err == nil {
		z.close()
		t.Fatal("accepted unpaired slot")
	}
	delete(tree, three)
	tree[two] = []byte(`{"lastOnline":"invalid","online":true,"lastXfer":{"kind":"get","bytes":13,"ms":2,"at":"2023-11-14T22:12:00Z"}}`)
	delete(index.Hashes, three)
	index.Hashes[two] = digestFile(tree[two])
	tree[wxbridge.HostIndexFile] = nativeJSON(index)
	z, err := readHostSnapshot(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	defer z.close()
	seen := workspace.ReadTelemetrySeen(z.stationSeen("ws01", 2))
	if seen.LastOnline != "" || seen.LastXfer == nil || seen.LastXfer.Bytes != 13 || bytes.Contains(z.stationSeen("ws01", 2), []byte("online")) {
		t.Fatal(seen)
	}
	f = hostCycle(t, f, false)
	rows := []workspace.Station{{Slot: 1, Online: true}}
	f.send(zoneInput{Op: "stations", ID: "ws01", Stations: &rows}, "stations")
	f.restart()
	tree, err = f.z.hostFiles(false)
	if err != nil || tree[one] == nil || tree[two] != nil {
		t.Fatal("wrong slot cleared", err)
	}
	telemetryAdmin(f, "{}")
	tree, err = f.z.hostFiles(false)
	if err != nil || tree[one] != nil || tree[two] != nil {
		t.Fatal("reset left history behind", err)
	}
}

func TestStationSeenLegacyBatch(t *testing.T) {
	f := collectionStart(t, false)
	f.z.legacyV19 = true
	telemetryAdmin(f, secondStationReading)
	telemetryAdmin(f, policyReading)
	if f.z.stationSeen("ws01", 2) != nil {
		t.Fatal("legacy batch retained absent slot")
	}
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 19
	}
	f.restart()
	if f.z.legacyV19 || f.z.stationSeen("ws01", 2) != nil {
		t.Fatal("legacy replay changed history")
	}
	telemetryAdmin(f, secondStationReading)
	telemetryAdmin(f, policyReading)
	f.restart()
	if f.z.stationSeen("ws01", 2) == nil {
		t.Fatal("new observation lost after replay")
	}
}

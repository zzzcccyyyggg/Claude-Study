package main

import (
	"bytes"
	"maps"
	"slices"
	"testing"
	"time"

	"wscompute/wxbridge"
)

const (
	seedPolicy   = "var/lib/workspace-compute/ws01/policy.json"
	seedRegistry = "var/lib/workspace-compute/ws01/stations.json"
	seedLive     = "study/stations/ws01.json"
	seedRun      = "run/workspace-compute/ws01/stations.json"
)

func policySeed(t *testing.T, tiers []string) wxbridge.BridgeTree {
	t.Helper()
	return wxbridge.BridgeTree{
		wxbridge.HostLimitsFile: []byte(fullProfile),
		wxbridge.HostStateFile: []byte(`{"version":1,"workspaces":{
			"ws01":{"state":"running","port":6768,"user":"lab_work","createdAt":"2025-01-01T00:00:00Z","updatedAt":"2025-01-01T00:00:00Z"},
			"ws02":{"state":"running","port":6769,"role":"comm","target":"ws01","contact":"合成主控","createdAt":"2025-01-01T00:00:00Z","updatedAt":"2025-01-01T00:00:00Z"}}}`),
		hostControl("ws02") + "contacts.json": []byte(`{"contacts":[{"name":"合成主控","agent":"claude"}]}`),
		hostControl("ws02") + "target-home":   []byte("/home/lab_work\n"),
		seedPolicy:                            nativeJSON(row{"server": []string{"task"}, "set": tiers}),
	}
}

func TestHostTaskPolicyFirstImport(t *testing.T) {
	for _, tiers := range [][]string{{}, {"task"}} {
		tree := policySeed(t, tiers)
		before := maps.Clone(tree)
		z, err := readHostSnapshot(t.Context(), tree)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(z.close)
		if !maps.EqualFunc(before, tree, bytes.Equal) || len(z.history.Host.Files) != len(tree)+1 ||
			z.history.Host.Files[seedRegistry] == nil || z.history.Host.Files[seedRun] != nil || z.history.Host.Files[seedLive] != nil {
			t.Fatal("initial policy changed the input or manufactured a publication")
		}
		f := &collectionFlow{t, z}
		f.restart()
		for _, session := range []*zoneSession{z, f.z} {
			status, e := session.manager.ComputeStatus("ws01")
			if e != nil || status.Mode != "single" || !slices.Equal(status.Set, tiers) || len(status.Stations) != 3 {
				t.Fatal(status, e)
			}
			for _, slot := range status.Stations {
				if slot.Paired || slot.Waiting || slot.Online || len(slot.Effective) != 0 {
					t.Fatal("policy created a station", slot)
				}
			}
			if _, e = session.manager.RouteStation("ws02", "ws01", 1); e == nil {
				t.Fatal("unpaired station became routable")
			}
		}
		for _, backup := range []bool{false, true} {
			copy, err := f.z.hostFiles(backup)
			if err != nil || copy[seedRegistry] == nil || !bytes.Equal(bytes.TrimSpace(copy[seedPolicy]), bytes.TrimSpace(tree[seedPolicy])) {
				t.Fatal("policy lost during export", err)
			}
			again, err := readHostSnapshot(t.Context(), copy)
			if err != nil {
				t.Fatal(err)
			}
			again.close()
		}
	}
}

func TestHostTaskPolicyRefusesAmbiguousSeed(t *testing.T) {
	for _, other := range []wxbridge.BridgeTree{
		{wxbridge.HostLimitsFile: []byte("COMPUTE=off\n"), seedPolicy: []byte(`{"server":[],"set":[]}`)},
		{wxbridge.HostLimitsFile: []byte("COMPUTE=task,native\n")},
		{wxbridge.HostLimitsFile: []byte("COMPUTE=task\nCOMPUTE_STATIONS=0\n")},
		{seedPolicy: []byte(`{"server":["task"],"set":["script"]}`)},
		{seedPolicy: []byte(`{"server":[],"set":["task"]}`)},
		{seedPolicy: []byte(`{"server":["task"],"set":[],"set":["task"]}`)},
		{seedLive: []byte(`{"v":1,"stations":[]}`)},
		{"home/lab_work/.local/state/pc/station": []byte("2\n")},
		{"var/lib/workspace-compute/ws01/seen-2.json": []byte(`{}`)},
		{"var/lib/workspace-compute/ws02/policy.json": []byte(`{"server":["task"],"set":[]}`)},
		{wxbridge.HostHistoryFile: []byte("missing index")},
	} {
		tree := policySeed(t, []string{})
		maps.Copy(tree, other)
		if z, err := readHostSnapshot(t.Context(), tree); err == nil {
			z.close()
			t.Fatal("accepted ambiguous policy", maps.Keys(other))
		}
		if tree[seedRegistry] != nil {
			t.Fatal("modified rejected source")
		}
	}
}

func TestHostTaskPolicyNeverRepairsHistory(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tree := policySeed(t, []string{})
	indexed := maps.Clone(tree)
	reindexRoles(indexed, hostManifest{Version: 1, At: at}, false)
	if _, err := checkHostFiles(indexed); err != nil {
		t.Fatal("fixture does not have a valid digest table", err)
	}
	if z, err := readHostSnapshot(t.Context(), indexed); err == nil {
		z.close()
		t.Fatal("completed an indexed copy without a registry")
	}
	for _, revision := range []uint8{30, 31, 33, 34, 36, zoneRevision} {
		for _, complete := range []bool{false, true} {
			files := maps.Clone(tree)
			if complete {
				files[seedRegistry] = []byte(`{"mode":"single","slots":{}}`)
			}
			h := zoneHistory{Version: 1, Epoch: at, QueueClock: true, SeedRevision: revision, Host: &hostSeed{Files: files}}
			checkpoint, err := h.checkpoint()
			if err != nil {
				t.Fatal(err)
			}
			z, err := restoreZones(t.Context(), checkpoint["snapshot"].([]byte))
			if z != nil {
				z.close()
			}
			if (err == nil) != complete {
				t.Fatal("replay changed its seed requirements", revision, complete, err)
			}
		}
	}
}

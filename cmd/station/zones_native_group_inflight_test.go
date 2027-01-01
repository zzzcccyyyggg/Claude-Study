package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

// Keep the administrator's private contact in state.json. As for an old
// installation, the profile is the only source of the active channel list.
func groupMarkerTree(t *testing.T) (wxbridge.BridgeTree, string) {
	t.Helper()
	f := collectionStart(t, false)
	tree, err := f.z.hostFiles(false)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := f.z.manager.Get("ws02")
	root := hostHome(c) + nativeRoot
	for key := range tree {
		if strings.HasPrefix(key, hostControl(c.ID)) || strings.HasPrefix(key, root) {
			delete(tree, key)
		}
	}
	delete(tree, wxbridge.HostIndexFile)
	delete(tree, hostRouteIndex(c.ID))
	tree[wxbridge.HostLimitsFile] = []byte("COMM=group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n")
	tree[root+"group-slots.json"] = []byte(`{"slots":{"项目组":7},"next":8}`)
	tree[root+"peers/g7/inflight.json"] = nativeJSON(row{"t": time.Now().Unix() - 10, "text": "核对数据"})
	return tree, root
}

func assertGroupRestart(t *testing.T, f *collectionFlow, want ...string) {
	t.Helper()
	state := f.send(zoneInput{Op: "bridge-status"}, "bridge-status")
	report := f.send(zoneInput{Op: "delivery-status"}, "delivery-status")
	if !slices.Equal(state["notes"].([]string), want) || !slices.Equal(report["problems"].([]string), want) ||
		state["sendq"] != 0 || len(f.z.turns) != 0 || f.z.sendCount() != 0 {
		t.Fatalf("unexpected problems or restarted work: notes=%v problems=%v sendq=%v", state["notes"], report["problems"], state["sendq"])
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestNativeGroupInflightProblem(t *testing.T) {
	tree, root := groupMarkerTree(t)
	marker := root + "peers/g7/inflight.json"
	before := bytes.Clone(tree[marker])
	z, err := readHostSnapshot(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(z.close)
	f := &collectionFlow{t, z}
	c, _ := z.manager.Get(z.comm)
	if z.wechat.PrimaryContact() != "" || len(c.Contacts) == 0 || c.Contacts[0].Name != "主控" {
		t.Fatal("expected an inactive private contact")
	}
	assertGroupRestart(t, f, "restarted")
	f.restart()
	assertGroupRestart(t, f, "restarted")
	assertGroupRestart(t, hostCycle(t, f, true), "restarted")
	plain, err := f.z.hostFiles(false)
	if err != nil || plain[marker] != nil || !bytes.Equal(before, tree[marker]) {
		t.Fatal("rewrote the source or exported a consumed marker", err)
	}
	assertGroupRestart(t, hostCycle(t, f, false))
}

func TestNativeGroupInflightHistory(t *testing.T) {
	tree, _ := groupMarkerTree(t)
	history := zoneHistory{Version: 1, QueueClock: true, Epoch: time.Now().UTC(), Host: &hostSeed{ImportID: freshImportID(), Files: tree}, SeedRevision: 43}
	old, err := replayConnectionHistory(t, &history)
	if err != nil {
		t.Fatal(err)
	}
	assertGroupRestart(t, old)
	// Pin the old CLI reply, independent of what a new advance would return.
	history.Events = []zoneRecord{{Dispatch: true, Revision: 43, Request: zoneInput{Op: "advance", Seconds: 1},
		Result: rowHash(row{"action": "flushed", "items": []row{}})}}
	before := nativeJSON(history)
	old, err = replayConnectionHistory(t, &history)
	if err != nil || !bytes.Equal(before, nativeJSON(old.z.history)) {
		t.Fatal("revision 43 history changed on restore", err)
	}
	assertGroupRestart(t, old)
	archived := hostCycle(t, old, true)
	archived.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	if h := archived.z.history; h.SeedRevision != 43 || len(h.Events) != 2 || h.Events[0].Revision != 43 || h.Events[1].Revision != zoneRevision {
		t.Fatal("lost old seed or event revision")
	}
	archived.restart()
	assertGroupRestart(t, archived)
	assertGroupRestart(t, hostCycle(t, archived, true))
	h := *archived.z.history
	h.Events = append(slices.Clone(h.Events), h.Events[0])
	if _, err := replayConnectionHistory(t, &h); err == nil {
		t.Fatal("accepted an event revision downgrade after 44")
	}
	history.SeedRevision = 44
	if _, err := replayConnectionHistory(t, &history); err == nil {
		t.Fatal("accepted a v43 event behind a v44 seed")
	}
	history.Events = nil
	current, err := replayConnectionHistory(t, &history)
	if err != nil {
		t.Fatal(err)
	}
	assertGroupRestart(t, current, "restarted")
}

func TestNativeGroupInflightBounds(t *testing.T) {
	tree, root := groupMarkerTree(t)
	epoch := time.Unix(1700000000, 0).UTC()
	marker := root + "peers/g7/inflight.json"
	slots := root + "group-slots.json"
	tree[marker] = nativeJSON(row{"t": epoch.Unix() - 86400, "text": "核对数据"})
	for _, tc := range []struct {
		name, key string
		raw       []byte
		problems  []string
	}{
		{"exact", marker, tree[marker], []string{"restarted"}},
		{"empty-preview", marker, nativeJSON(row{"t": epoch.Unix(), "text": ""}), []string{"restarted"}},
		{"expired", marker, nativeJSON(row{"t": epoch.Unix() - 86401, "text": "示例"}), nil},
		{"missing-preview", marker, nativeJSON(row{"t": epoch.Unix()}), nil},
		{"malformed-preview", marker, nativeJSON(row{"t": epoch.Unix(), "text": 42}), nil},
		{"null-preview", marker, nativeJSON(row{"t": epoch.Unix(), "text": nil}), nil},
		{"non-gist", marker, nativeJSON(row{"t": epoch.Unix(), "text": "示例\n换行"}), nil},
		{"unknown-sender", marker, nativeJSON(row{"t": epoch.Unix(), "text": "示例", "sender": "张三"}), nil},
		{"missing-time", marker, nativeJSON(row{"text": "示例"}), nil},
		{"boolean-time", marker, nativeJSON(row{"t": true, "text": "示例"}), nil},
		{"float-time", marker, nativeJSON(row{"t": 1699999999.5, "text": "示例"}), nil},
		{"long-preview", marker, nativeJSON(row{"t": epoch.Unix(), "text": strings.Repeat("示", 21)}), nil},
		{"truncated-preview", marker, nativeJSON(row{"t": epoch.Unix(), "text": strings.Repeat("示", 20) + "…"}), []string{"restarted"}},
		{"guessed-slot", slots, []byte(`{"slots":{},"next":7}`), nil},
		{"duplicate-slot", slots, []byte(`{"slots":{"项目组":7,"旧群":7},"next":8}`), nil},
		{"retired-contact", root + "peers.json", []byte(`{"slots":{"项目组":1},"next":2}`), nil},
		{"private-enabled", wxbridge.HostLimitsFile, []byte(fullProfile), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := maps.Clone(tree)
			cp[tc.key] = tc.raw
			h := zoneHistory{Version: 1, QueueClock: true, Epoch: epoch, Host: &hostSeed{Files: cp}, SeedRevision: zoneRevision}
			f, err := replayConnectionHistory(t, &h)
			if err != nil {
				t.Fatal(err)
			}
			assertGroupRestart(t, f, tc.problems...)
		})
	}
}

func TestNativeGroupInflightIndexes(t *testing.T) {
	tree, root := groupMarkerTree(t)
	z, err := readHostSnapshot(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(z.close)
	plain, err := z.hostFiles(false)
	if err != nil {
		t.Fatal(err)
	}
	// Even a matching checksum table denotes a projection, not the original
	// unindexed group marker. Exercise the two index checks independently.
	for _, tc := range []struct {
		name        string
		host, route bool
	}{
		{"host", true, false}, {"route", false, true}, {"both", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := maps.Clone(plain)
			const rel = "peers/g7/inflight.json"
			cp[root+rel] = tree[root+rel]
			key := hostRouteIndex(z.comm)
			if tc.route {
				var m nativeIndex
				if err := json.Unmarshal(cp[key], &m); err != nil {
					t.Fatal(err)
				}
				m.Hashes[nativeRoot+rel] = digestFile(cp[root+rel])
				cp[key] = nativeJSON(m)
			} else {
				delete(cp, key)
			}
			var index hostManifest
			if err := json.Unmarshal(cp[wxbridge.HostIndexFile], &index); err != nil {
				t.Fatal(err)
			}
			delete(cp, wxbridge.HostIndexFile)
			if tc.host {
				index.Hashes = map[string]string{}
				for k, v := range cp {
					index.Hashes[k] = digestFile(v)
				}
				cp[wxbridge.HostIndexFile] = nativeJSON(index)
			}
			h := zoneHistory{Version: 1, QueueClock: true, Epoch: z.now, Host: &hostSeed{Files: cp}, SeedRevision: zoneRevision}
			f, err := replayConnectionHistory(t, &h)
			if err != nil {
				t.Fatal(err)
			}
			assertGroupRestart(t, f)
		})
	}
}

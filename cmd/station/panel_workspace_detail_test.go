package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

func checkedPanelRecord(t *testing.T, detail row) row {
	t.Helper()
	record, ok := detail["record"].(row)
	if !ok {
		t.Fatal("workspace detail is missing its static record")
	}
	fields := strings.Fields("id user role state failedStep homeKept port cpus memoryMB setupVersion setupMissing components target contact contacts groups link xfer openPorts openPortNames identity")
	slices.Sort(fields)
	if got := slices.Sorted(maps.Keys(record)); !slices.Equal(got, fields) {
		t.Fatalf("unexpected record fields %v", got)
	}
	return record
}

func TestPanelWorkspaceDetailLifecycle(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	z := f.p.z
	read := func() row { return f.call("GET", "/ws01", "", 200) }
	plain := func() row {
		return z.panelAPI(&panelRequest{Method: "GET", Path: panelCollectionPath + "/ws01"})["data"].(row)
	}
	if _, err := z.observeLifecycle("ws01", "stop", nil); err != nil {
		t.Fatal(err)
	}
	if state := read()["state"]; state != "stopped" {
		t.Fatal(state)
	}
	// The service started successfully before the synthetic failure at enable.
	v, err := z.observeLifecycle("ws01", "start", []byte(`{"failAt":"enable"}`))
	if err == nil || v.State != "failed" || v.DerivedState != "running" || z.ingressReady() {
		t.Fatal("unexpected lifecycle fixture")
	}
	original := plain()
	before := z.manager.History("ws01")
	view := read()
	rec := checkedPanelRecord(t, view)
	if rec["state"] != "failed" || rec["failedStep"] != "启用单元" || view["state"] != "running" ||
		view["derivedState"] != "running" || view["failedStep"] != nil || view["id"] != "ws01" || view["role"] != "work" {
		t.Fatal("record and display state were not separated")
	}
	card := f.list()["ws01"]
	if card["state"] != "failed" || card["failedStep"] != "启用单元" || card["record"] != nil {
		t.Fatal("detail changed the list")
	}
	again := plain()
	if !reflect.DeepEqual(again, original) || again["record"] != nil || again["state"] != "failed" ||
		z.ingressReady() || !slices.Equal(before, z.manager.History("ws01")) {
		t.Fatal("HTTP presentation changed the underlying lifecycle or zone response")
	}
}

func TestPanelWorkspaceDetailIdentity(t *testing.T) {
	const stamp = "2026-01-02T12:00:00Z"
	areas := row{}
	for i, id := range []string{"ws01", "ws02", "ws03"} {
		areas[id] = row{"port": 6768 + i, "state": "stopped", "createdAt": stamp, "updatedAt": stamp, "home": "private-placeholder"}
	}
	defaults := row{"timezone": "America/Los_Angeles", "locale": "C.UTF-8", "screen": "1600x900", "machineIdSet": false}
	custom := row{"timezone": "Europe/Paris", "locale": "fr_FR.UTF-8", "screen": "1920x1080", "machineIdSet": true}
	areas["ws02"].(row)["identity"] = defaults
	areas["ws03"].(row)["identity"] = custom
	source, err := json.Marshal(row{"version": 1, "workspaces": areas})
	if err != nil {
		t.Fatal(err)
	}
	m, err := workspace.LoadNativeState(source)
	if err != nil {
		t.Fatal(err)
	}
	before, err := m.NativeState()
	if err != nil {
		t.Fatal(err)
	}
	f := newPanelComputeFixture(t, true)
	f.p.z.manager = m
	check := func(id string, region row, configured bool) {
		t.Helper()
		want := maps.Clone(region)
		want["configured"] = configured
		card := f.list()[id]
		view := f.call("GET", "/"+id, "", 200)
		rec := checkedPanelRecord(t, view)
		if !reflect.DeepEqual(card["identity"], want) || !reflect.DeepEqual(rec["identity"], want) ||
			rec["id"] != id || view["id"] != id || card["record"] != nil {
			t.Fatalf("wrong region for %s", id)
		}
		encoded, err := json.Marshal(view)
		if err != nil || bytes.Contains(encoded, []byte("private-placeholder")) || bytes.Contains(encoded, []byte(`"machineId"`)) {
			t.Fatal("private data in detail")
		}
	}
	check("ws01", defaults, false)
	check("ws02", defaults, true)
	check("ws03", custom, true)
	if _, flag, err := m.PanelIdentity("ws08"); err != workspace.ErrNotFound || flag {
		t.Fatal("unknown workspace acquired a region")
	}
	after, err := m.NativeState()
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("reading the panel changed native state")
	}
	if _, err := m.ClearLocale("ws03"); err != nil {
		t.Fatal(err)
	}
	check("ws03", defaults, false)
}

func TestPanelWorkspaceDetailDisplayRules(t *testing.T) {
	valid := "启用单元"
	limit := strings.Repeat("项", 20)
	long := limit + "目"
	unsafe := "bad/step"
	for _, tt := range []struct {
		derived string
		step    *string
		state   string
		reason  any
	}{
		{"failed", &valid, "failed", valid},
		{"failed", &limit, "failed", limit},
		{"failed", nil, "failed", "对账"},
		{"failed", &long, "failed", "对账"},
		{"failed", &unsafe, "failed", "对账"},
		{"absent", &valid, "failed", "对账"},
		{"starting", &valid, "failed", "对账"},
		{"", nil, "failed", "对账"},
		{"destroyed", &valid, "destroyed", nil},
		{"stopped", &valid, "stopped", nil},
		{"running", &valid, "running", nil},
	} {
		if state, step := panelDetailState(tt.derived, tt.step); state != tt.state || step != tt.reason {
			t.Fatalf("%s returned %s/%v", tt.derived, state, step)
		}
	}
	f := newPanelComputeFixture(t, true)
	rec, err := f.p.z.manager.Allocate(workspace.CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	view := f.call("GET", "/"+rec.ID, "", 200)
	if view["derivedState"] != "absent" || view["state"] != "failed" || view["failedStep"] != "对账" ||
		checkedPanelRecord(t, view)["state"] != "allocating" {
		t.Fatal("missing observation did not preserve the allocation")
	}
}

func TestPanelWorkspaceDetailCaches(t *testing.T) {
	f := newPanelComputeFixture(t, true)
	m := f.p.z.manager
	work, err := m.Create(workspace.CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	comm, err := m.Create(workspace.CreateRequest{Role: workspace.Comm, Target: work.ID, Contact: "合成主控"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{work.ID, comm.ID} {
		if _, err := m.StartObserved(id, nil); err != nil {
			t.Fatal(err)
		}
	}
	sample := postPanelMemory(t, f.p, work.ID, panelSample)
	for _, id := range []string{work.ID, comm.ID} {
		v := f.call("GET", "/"+id, "", 200)
		rec := checkedPanelRecord(t, v)
		if v["state"] != "running" || rec["state"] != "running" ||
			id == work.ID && !reflect.DeepEqual(v["memoryNow"], sample) ||
			id == comm.ID && (v["wxbridge"] == nil || rec["target"] != work.ID || rec["contact"] != "合成主控") {
			t.Fatal("missing initial presentation", id)
		}
		// No desktop was started. A later synthetic setup observation makes
		// the display fail without changing the running record or allocation.
		if err := m.SetAgentSnapshot(id, workspace.AgentSnapshot{SetupVersion: 1}); err != nil {
			t.Fatal(err)
		}
		v = f.call("GET", "/"+id, "", 200)
		rec = checkedPanelRecord(t, v)
		if v["state"] != "failed" || v["failedStep"] != "对账" || rec["state"] != "running" ||
			rec["failedStep"] != nil || v["wxbridge"] != nil || v["memoryNow"] != nil {
			t.Fatal("failed presentation inherited a cache entry", id)
		}
	}
	rows := f.list()
	if !reflect.DeepEqual(rows[work.ID]["memoryNow"], sample) || rows[comm.ID]["wxbridge"] == nil {
		t.Fatal("detail discarded the current running interval's list observations")
	}
}

func TestPanelWorkspaceDetailIsolated(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	f.call("GET", "/ws08", "", 404)
	for _, path := range []string{"/api/host", panelCollectionPath + "/ws01/compute"} {
		var data row
		panelJSON(t, f.p, panelFixtureRequest(t, "GET", path, ""), 200, "", &data)
		if _, ok := data["record"]; ok {
			t.Fatal("record leaked to", path)
		}
	}
}

func TestPanelWorkspaceDetailStored(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "session")
	var saved []byte
	var record row
	for round := range 2 {
		func() {
			s, err := wxbridge.OpenStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			z, err := loadStoredHost(t.Context(), s, s.Created(), true)
			if err != nil {
				t.Fatal(err)
			}
			defer z.close()
			z.store = s
			p := &localPanel{z: z, host: panelFixtureHost}
			defer p.stopComputeCache()
			f := &panelComputeFixture{t: t, p: p}
			if round == 0 {
				created := f.call("POST", "", `{"name":"静态详情"}`, 202)
				if _, ok := created["record"]; ok {
					t.Fatal("creation response changed")
				}
				saved, err = s.ReadBytes("session.json")
				if err != nil {
					t.Fatal(err)
				}
			}
			n := len(z.history.Events)
			got := checkedPanelRecord(t, f.call("GET", "/ws01", "", 200))
			if round == 0 {
				record = got
			} else if !reflect.DeepEqual(got, record) {
				t.Fatal("detail changed after reopening")
			}
			after, err := s.ReadBytes("session.json")
			if err != nil || n == 0 || len(z.history.Events) != n || !bytes.Equal(saved, after) {
				t.Fatal("reading a detail changed the durable history", err)
			}
		}()
	}
}

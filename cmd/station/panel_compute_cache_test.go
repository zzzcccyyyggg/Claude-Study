package main

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"wscompute/workspace"
)

type panelComputeFixture struct {
	t     *testing.T
	p     *localPanel
	now   time.Time
	queue []func()
}

func newPanelComputeFixture(t *testing.T, empty bool) *panelComputeFixture {
	t.Helper()
	f := &panelComputeFixture{t: t, now: time.Date(2026, 1, 2, 12, 0, 0, 500, time.FixedZone("demo", 8*3600))}
	if empty {
		f.p = emptyPanelFixture(t)
	} else {
		z, err := newZones()
		if err != nil {
			t.Fatal(err)
		}
		f.p = &localPanel{host: panelFixtureHost, z: z}
		t.Cleanup(z.close)
	}
	f.p.computeCache.clock = func() time.Time { return f.now }
	f.p.computeCache.enqueue = func(fn func()) { f.queue = append(f.queue, fn) }
	t.Cleanup(f.p.stopComputeCache)
	return f
}

func (f *panelComputeFixture) run(n int) {
	f.t.Helper()
	if len(f.queue) != n {
		f.t.Fatalf("pending refreshes = %d, want %d", len(f.queue), n)
	}
	for _, fn := range f.queue {
		fn()
	}
	f.queue = nil
}

func (f *panelComputeFixture) list() map[string]row {
	f.t.Helper()
	var a []row
	panelJSON(f.t, f.p, panelFixtureRequest(f.t, "GET", panelCollectionPath, ""), 200, "", &a)
	m := map[string]row{}
	for _, r := range a {
		m[r["id"].(string)] = r
	}
	return m
}

func (f *panelComputeFixture) call(method, suffix, body string, status int) row {
	f.t.Helper()
	var v row
	panelJSON(f.t, f.p, panelFixtureRequest(f.t, method, panelCollectionPath+suffix, body), status, "", &v)
	return v
}

func (f *panelComputeFixture) badge() row {
	f.t.Helper()
	item := f.list()["ws01"]
	if item == nil {
		f.t.Fatal("missing workspace")
	}
	badge, _ := item["compute"].(row)
	return badge
}

func TestPanelComputeCacheLazyList(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	list := f.list()
	work, comm := list["ws01"], list["ws02"]
	inv := work["stationInventory"].(row)
	if work["compute"] != nil || inv["mode"] != "single" || inv["taskEnabled"] != true ||
		len(inv["stations"].([]any)) != 2 || comm["stationInventory"] != nil || comm["compute"] != nil {
		t.Fatal(list)
	}
	// The first refresh is still queued. Waiting does not trigger a second
	// one. TTL starts at completion, not at the first request.
	f.now = f.now.Add(time.Minute)
	if f.badge() != nil {
		t.Fatal("observed an unfinished refresh")
	}
	f.run(1)
	want := row{"paired": true, "online": true, "waiting": false, "paused": false,
		"pairedCount": float64(2), "onlineCount": float64(2)}
	if got := f.badge(); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	// A changed pairing is immediately editable even while the badge is stale.
	if err := f.p.z.manager.SetStations("ws01", "multi", []workspace.Station{{Slot: 2, Label: "第二台"}}); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(15*time.Second - time.Nanosecond)
	item := f.list()["ws01"]
	inv = item["stationInventory"].(row)
	if !reflect.DeepEqual(item["compute"], want) || inv["mode"] != "multi" ||
		len(inv["stations"].([]any)) != 1 || inv["stations"].([]any)[0].(row)["slot"] != float64(2) {
		t.Fatal(item)
	}
	f.run(0)
	f.now = f.now.Add(time.Nanosecond)
	if !reflect.DeepEqual(f.badge(), want) || !reflect.DeepEqual(f.badge(), want) {
		t.Fatal("expiry should still serve old badge")
	}
	f.run(1)
	if got := f.badge(); got["online"] != false || got["pairedCount"] != nil {
		t.Fatal(got)
	}
	// The original synchronous CLI collection retains its exact structure.
	raw := f.p.z.panelAPI(&panelRequest{Method: "GET", Path: panelCollectionPath})["data"].([]row)[0]
	if raw["stationInventory"] != nil || raw["compute"].(row)["mode"] != "multi" {
		t.Fatal(raw)
	}
}

func TestPanelComputeCacheRefreshFailureAndDisabled(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	f.badge()
	f.run(1)
	f.p.z.telemetry = map[string]workspace.TelemetryFixture{"ws01": {MaxStations: 4}}
	f.now = f.now.Add(15 * time.Second)
	item := f.list()["ws01"]
	if item["compute"] == nil || len(item["stationInventory"].(row)["stations"].([]any)) != 2 {
		t.Fatal(item)
	}
	f.run(1)
	delete(f.p.z.telemetry, "ws01")
	f.now = f.now.Add(15*time.Second - time.Millisecond)
	if f.badge() != nil {
		t.Fatal("a failed background read kept the stale badge")
	}
	f.run(0)
	f.now = f.now.Add(time.Millisecond)
	f.badge()
	f.run(1)
	if f.badge() == nil {
		t.Fatal("successful retry missing")
	}
	if _, err := f.p.z.manager.LoadHostProfile([]byte("COMPUTE=off")); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(15 * time.Second)
	f.badge()
	f.run(1)
	if _, err := f.p.z.manager.LoadHostProfile([]byte("COMPUTE=task\nCOMPUTE_STATIONS=3")); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(10*time.Minute - time.Millisecond)
	if f.badge() != nil {
		t.Fatal("disabled entry did not honor long TTL")
	}
	f.run(0)
	f.now = f.now.Add(time.Millisecond)
	if f.badge() != nil {
		t.Fatal("cold re-enable skipped asynchronous refresh")
	}
	f.run(1)
	if f.badge() == nil {
		t.Fatal("missing after re-enable")
	}
}

func TestPanelComputeCacheDirectReadsAndActions(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	const path = "/ws01/compute"
	detail := f.call("GET", path, "", 200)
	if detail["lastOnline"] != nil || f.badge()["onlineCount"] != float64(2) {
		t.Fatal(detail)
	}
	f.run(0)
	// A failed GET must not replace or renew a successful value. A successful
	// mutation followed by a failed read returns only the fallback detail.
	f.p.z.telemetry = map[string]workspace.TelemetryFixture{"ws01": {MaxStations: 4}}
	f.now = f.now.Add(14 * time.Second)
	f.call("GET", path, "", 400)
	placeholder := f.call("POST", path+"/tiers", `{"tiers":[]}`, 200)
	if placeholder["enabled"] != true || placeholder["paired"] != false || placeholder["stations"] != nil {
		t.Fatal(placeholder)
	}
	f.now = f.now.Add(time.Second)
	if got := f.badge(); got["onlineCount"] != float64(2) {
		t.Fatal(got)
	}
	delete(f.p.z.telemetry, "ws01")
	f.run(1)
	for _, tc := range []struct{ route, body string }{
		{"/tiers", `{"tiers":["task"]}`}, {"/mode", `{"mode":"multi"}`}, {"/disconnect", `{"slot":2}`},
	} {
		f.now = f.now.Add(time.Minute)
		f.call("POST", path+tc.route, tc.body, 200)
		v := f.badge()
		if v["online"] != true || (v["onlineCount"] == nil) != (tc.route == "/disconnect") {
			t.Fatal(tc.route, v)
		}
		f.run(0)
	}
}

func TestPanelComputeCacheOnlineEvidence(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	const path = "/ws01/compute"
	const old = "2023-11-14T22:13:20Z"
	const x = `{"lastXfer":{"kind":"get","bytes":20,"ms":8,"at":"2023-11-14T22:13:20Z"}}`
	z := f.p.z
	z.telemetry = map[string]workspace.TelemetryFixture{"ws01": {Slots: []workspace.TelemetryObservation{
		{Slot: 1, Seen: json.RawMessage(x)}, {Slot: 2, Seen: json.RawMessage(x)}, {Slot: 3, Seen: json.RawMessage(x)},
	}}}
	before := string(nativeJSON(z.telemetry))
	r := f.call("GET", path, "", 200)
	s := r["stations"].([]any)
	if r["lastOnline"] != "2026-01-02T04:00:00Z" || s[0].(row)["lastOnline"] != r["lastOnline"] ||
		s[1].(row)["lastOnline"] != r["lastOnline"] || s[2].(row)["lastOnline"] != nil ||
		r["lastXfer"].(row)["at"] != old || string(nativeJSON(z.telemetry)) != before {
		t.Fatal(r)
	}
	z.telemetry["ws01"] = workspace.TelemetryFixture{Slots: []workspace.TelemetryObservation{
		{Slot: 1, Unavailable: true, Seen: json.RawMessage(`{"lastOnline":"2023-11-14T22:13:20Z"}`)},
		{Slot: 2, Body: json.RawMessage(`{"online":true}`)},
	}}
	f.now = f.now.Add(time.Second)
	r = f.call("GET", path, "", 200)
	s = r["stations"].([]any)
	if r["online"] != false || r["lastOnline"] != old || s[0].(row)["lastOnline"] != old ||
		s[1].(row)["lastOnline"] != "2026-01-02T04:00:01Z" || f.badge()["onlineCount"] != float64(1) {
		t.Fatal(r)
	}
	f.run(0)
}

func TestPanelComputeCacheIndependentWorkspaceAndReuse(t *testing.T) {
	f := newPanelComputeFixture(t, true)
	const create = `{"name":"甲","cpus":1,"memoryMB":2048}`
	f.call("POST", "", create, 202)
	f.call("POST", "", `{"name":"乙","cpus":1,"memoryMB":2048}`, 202)
	m := f.p.z.manager
	if err := m.SetStations("ws01", "single", []workspace.Station{{Slot: 1, Online: true}}); err != nil {
		t.Fatal(err)
	}
	f.call("POST", "/ws02/stop", `{}`, 200)
	f.list()
	f.run(2)
	items := f.list()
	if items["ws01"]["compute"].(row)["online"] != true || items["ws02"]["compute"].(row)["paired"] != false {
		t.Fatal(items)
	}
	f.now = f.now.Add(15 * time.Second)
	f.list()
	f.call("POST", "/ws01/destroy", `{"name":"甲","deleteHome":true}`, 200)
	created := f.call("POST", "", create, 202)
	if created["id"] != "ws01" || f.badge() != nil {
		t.Fatal("same-name reallocation inherited a badge", created)
	}
	// The previous read was pending at destruction. It must not publish
	// into the new allocation, even if both now have an entry for ws01.
	f.queue[0]()
	f.queue = f.queue[1:]
	if f.badge() != nil {
		t.Fatal("retired refresh leaked into a new workspace")
	}
	f.run(2)
	if got := f.badge(); got["paired"] != false {
		t.Fatal(got)
	}
}

func TestPanelComputeCacheShutdown(t *testing.T) {
	f := newPanelComputeFixture(t, false)
	f.p.computeCache.enqueue = nil
	f.p.computeCache.clock = nil
	if f.badge() != nil {
		t.Fatal("first response should not wait for the worker")
	}
	f.p.stopComputeCache()
	if f.p.computeCache.entries != nil || !f.p.computeCache.stopped {
		t.Fatal("cache survived HTTP shutdown")
	}
}

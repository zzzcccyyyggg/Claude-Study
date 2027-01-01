package main

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/workspace"
)

func TestHostRefreshPanelTimer(t *testing.T) {
	f := collectionStart(t, false)
	runProfilePoll(f, row{"hostLimits": narrowProfile, "computeWriteFailed": []string{"ws01"}, "commWriteFailed": []string{"ws02"}}, 0, 0)
	f.restart()
	z := f.z
	p := localPanel{z: z}
	store := &refusingPanelStorage{}
	z.store = store
	defer func() { z.store = nil }()
	start := z.now
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	p.pollStationAt(cancelled, start)
	if store.writes != 0 || !z.hostContactsPending() || !z.manager.HostRefreshPending() {
		t.Fatal("cancelled tick modified installed files")
	}
	p.pollStationAt(t.Context(), start.Add(time.Minute))
	if p.storeFailed || store.writes != 1 || len(z.history.Events) != 2 || z.hostContactsPending() || z.manager.HostRefreshPending() || z.now != start {
		t.Fatal("timer did not persist the repair at the current bridge time")
	}
	p.pollStationAt(t.Context(), start.Add(90*time.Second))
	if store.writes != 1 || len(z.history.Events) != 2 || len(z.history.StationPolls) != 0 {
		t.Fatal("idle panel repeated a completed retry")
	}
	f.restart()
	if f.z.roster != z.roster || f.z.hostContactsPending() || f.z.manager.HostRefreshPending() {
		t.Fatal("replayed timer lost the completed writes")
	}
}

func TestHostRefreshPanelSaveFailure(t *testing.T) {
	f := collectionStart(t, false)
	runProfilePoll(f, row{"hostLimits": narrowProfile, "commWriteFailed": []string{"ws02"}}, 0, 1)
	p := localPanel{z: f.z}
	store := &refusingPanelStorage{fail: true}
	f.z.store = store
	defer func() { f.z.store = nil }()
	p.pollStationAt(t.Context(), f.z.now)
	p.pollStationAt(t.Context(), f.z.now.Add(30*time.Second))
	if !p.storeFailed || !f.z.fenced || store.writes != 1 {
		t.Fatal("panel continued after an uncommitted repair")
	}
}

const (
	fullProfile     = "COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n"
	narrowProfile   = "COMM=group\nCOMPUTE=task\nCOMPUTE_STATIONS=1\n"
	disabledProfile = "COMM=off\nCOMPUTE=off\nCOMPUTE_STATIONS=1\n"
)

func runProfilePoll(f *collectionFlow, fields row, comm, work int) {
	f.t.Helper()
	out := f.send(pollCommand(string(nativeJSON(fields))), "admin")
	report, ok := out["data"].(workspace.FWCompatReport)
	if out["ok"] != true || !ok || report.CommControl != comm || report.ComputeLimits != work {
		f.t.Fatal(out, comm, work)
	}
	text := string(nativeJSON(report))
	if strings.Contains(text, "\"commControl\"") != (comm > 0) || strings.Contains(text, "\"computeLimits\"") != (work > 0) {
		f.t.Fatal(text)
	}
}

func TestHostRefreshWriteFailuresAndColdRetry(t *testing.T) {
	f := collectionStart(t, false)
	original := f.z.roster
	before, err := f.z.manager.NativeControl("ws02")
	if err != nil {
		t.Fatal(err)
	}
	runProfilePoll(f, row{"hostLimits": narrowProfile, "commWriteFailed": []string{"ws02"}, "computeWriteFailed": []string{"ws01"}}, 0, 0)
	if !f.z.hostContactsPending() || !f.z.manager.HostRefreshPending() || f.z.roster != original {
		t.Fatal("lost failed writes")
	}
	if _, err := f.z.hostFiles(false); err == nil {
		t.Fatal("exported a stale roster as current")
	}
	tree, err := f.z.hostFiles(true)
	if err != nil || !bytes.Equal(tree[hostControl("ws02")+"contacts.json"], before["contacts.json"]) {
		t.Fatal("backup overwrote the previous contacts before a successful write", err)
	}
	f.restart()
	g := hostCycle(t, f, true)
	for _, p := range []*collectionFlow{f, g} {
		if !p.z.hostContactsPending() || !p.z.manager.HostRefreshPending() {
			t.Fatal("pending writes lost after restore")
		}
		runProfilePoll(p, row{"computeSeen": []stationPoll{}}, 1, 1)
		if p.z.hostContactsPending() || p.z.manager.HostRefreshPending() || p.z.roster == original {
			t.Fatal("did not repair both writes")
		}
		n := len(p.z.history.Events)
		runProfilePoll(p, row{"hostLimits": narrowProfile}, 0, 0)
		runProfilePoll(p, row{}, 0, 0)
		if len(p.z.history.Events) != n {
			t.Fatal("unchanged profile recorded twice")
		}
		p.restart()
		if string(p.z.manager.NativeLimits()) != narrowProfile {
			t.Fatal("lost installed profile")
		}
		runProfilePoll(p, row{"hostLimits": fullProfile}, 1, 1)
		if p.z.roster != original {
			t.Fatal("lost administrator contacts")
		}
	}
}

func TestHostRefreshBothOffCanMigrate(t *testing.T) {
	f := collectionStart(t, false)
	orig := f.z.roster
	runProfilePoll(f, row{"hostLimits": disabledProfile}, 1, 1)
	if f.z.ingressReady() || f.z.manager.ValidTarget("ws02") || len(f.z.wechat.ChatState()) > 0 {
		t.Fatal("disabled communication still available")
	}
	for _, backup := range []bool{true, false} {
		g := hostCycle(t, f, backup)
		if g.z.comm != "ws02" || g.z.ingressReady() || len(g.z.wechat.ChatState()) != 0 {
			t.Fatal("restored a disabled chat")
		}
		runProfilePoll(g, row{"hostLimits": fullProfile}, 1, 1)
		if g.z.roster != orig || !g.z.ingressReady() {
			t.Fatal("chat configuration did not return")
		}
		s := telemetryAdmin(g, "")
		if !s.Enabled || len(s.Set) != 0 || len(s.Effective) != 0 || !s.Paired {
			t.Fatal("implicitly restored revoked task authority", s)
		}
		if r := policyAdmin(g, "set", "ws01", `{"tiers":["task"]}`); r["ok"] != true {
			t.Fatal(r)
		}
		g.restart()
		if s = telemetryAdmin(g, ""); !slices.Equal(s.Set, []string{"task"}) {
			t.Fatal(s)
		}
	}
}

func TestHostRefreshAtomicInputAndPreview(t *testing.T) {
	f := collectionStart(t, false)
	original := f.z.roster
	f.send(zoneInput{Op: "host-features", Params: []string{disabledProfile}}, "host-features")
	for _, bad := range []string{
		`"hostLimits":null`, `"HostLimits":"COMM=off"`, `"hostLimits":false`,
		`"hostLimits":"COMM=off","hostLimits":"COMM=group"`,
		`"hostLimits":"COMM=off","computeWriteFailed":["ws02"]`,
		`"hostLimits":"COMM=off","commWriteFailed":["ws02","ws02"]`,
		`"hostLimits":"COMM=off","commWriteFailed":["ws01"]`,
		`"hostLimits":"COMM=off","commWriteFailed":["ws08"]`,
		`"hostLimits":"COMM=off","commWriteFailed":null`,
		`"hostLimits":"COMM=off","refresh":{"computeLimits":1}`,
		`"hostLimits":"COMM=off","refresh":{"CommControl":0}`,
		`"hostLimits":"COMM=off","links":{"added":99}`,
		`"hostLimits":"COMM=off","linkInventory":{"invalid":true}`,
		`"hostLimits":"COMPUTE=task,native"`, `"hostLimits":"NOT_AN_OPTION=1"`,
		`"hostLimits":"` + strings.Repeat("a", 4097) + `"`, `"commWriteFailed":[]`,
	} {
		r := f.send(pollCommand(`{"computeSeen":[{"id":"ws01","slot":1,"body":{"online":true}}],`+bad+`}`), "admin")
		if r["ok"] != false || len(f.z.history.Events) != 0 || string(f.z.manager.NativeLimits()) != fullProfile ||
			f.z.stationSeen("ws01", 1) != nil || f.z.roster != original || f.z.hostContactsPending() {
			t.Fatalf("partial write for %.90s: %v", bad, r)
		}
	}
}

func TestHostRefreshOrderingAndHistory(t *testing.T) {
	f := collectionStart(t, false)
	seen := []stationPoll{{ID: "ws01", Slot: 1, Body: &stationPollBody{Online: true}}}
	runProfilePoll(f, row{"hostLimits": "# discarded\n" + disabledProfile, "computeSeen": seen}, 1, 1)
	if f.z.stationSeen("ws01", 1) != nil {
		t.Fatal("recorded a station after disabling compute")
	}
	h := f.z.history
	if len(h.Events) != 1 || h.Events[0].Revision != zoneRevision || bytes.Contains(nativeJSON(h), []byte("discarded")) {
		t.Fatal("invalid normalized host receipt")
	}
	runProfilePoll(f, row{"hostLimits": narrowProfile, "computeSeen": seen}, 1, 1)
	if f.z.stationSeen("ws01", 1) == nil {
		t.Fatal("missed observation after enabling compute")
	}
	f.restart()
	if f.z.stationSeen("ws01", 1) == nil {
		t.Fatal("lost observation after replay")
	}
	original := h.Events[1]
	for _, rev := range []uint8{33, 34, 35, 36, 37, 38, zoneRevision} {
		h.Events[1] = original
		h.Events[1].Revision = rev
		if rev == zoneRevision {
			changed := bytes.Replace(original.Request.Admin.Payload, []byte("COMM=group"), []byte("COMM=private"), 1)
			if bytes.Equal(changed, original.Request.Admin.Payload) {
				t.Fatal("missing host limits in current revision")
			}
			h.Events[1].Request = pollCommand(string(changed))
		}
		if _, err := replayConnectionHistory(t, h); err == nil {
			t.Fatal("accepted altered installation receipt", rev)
		}
	}
	h.Events = h.Events[:1]
	h.Events[0].Revision = 33
	if _, err := replayConnectionHistory(t, h); err == nil {
		t.Fatal("pre-refresh history accepted new fields")
	}
}

func TestHostRefreshComputeRetryNative(t *testing.T) {
	f := collectionStart(t, false)
	runProfilePoll(f, row{"hostLimits": narrowProfile, "computeWriteFailed": []string{"ws01"}}, 1, 0)
	for _, backup := range []bool{true, false} {
		g := hostCycle(t, f, backup)
		if !g.z.manager.HostRefreshPending() {
			t.Fatal("missing pending publication")
		}
		runProfilePoll(g, row{}, 0, 1)
		files, err := g.z.manager.NativeStations("ws01")
		var doc struct {
			Max      int
			Stations []json.RawMessage
		}
		if err != nil || json.Unmarshal(files["compute/stations.json"], &doc) != nil || doc.Max != 1 || len(doc.Stations) != 2 {
			t.Fatal(err, doc)
		}
	}
}

func TestHostRefreshMalformedDisablesWithoutSavingInput(t *testing.T) {
	f := collectionStart(t, false)
	invalid := "COMM=group\nCOMM=off\nCOMPUTE=bad-tier\nCOMPUTE_STATIONS=04\n"
	runProfilePoll(f, row{"hostLimits": invalid}, 1, 1)
	check := func(g *collectionFlow) {
		t.Helper()
		current := g.z.manager.HostProfile()
		if current.Comm || current.Compute || current.CommValid || current.ComputeValid || current.MaxStations != 1 {
			t.Fatal("invalid profile left features enabled", current)
		}
		view := g.send(zoneInput{Op: "host-features"}, "host-features")["data"].(workspace.HostFeatures)
		if view.Comm.Valid || view.Compute.Valid || view.Compute.Enabled || view.Comm.Comm {
			t.Fatal(view)
		}
		if bytes.Contains(nativeJSON(g.z.history), []byte("bad-tier")) || string(g.z.installedLimits()) != "COMM=\nCOMPUTE=\nCOMPUTE_STATIONS=1\n" {
			t.Fatal("invalid option retained verbatim or mistaken for deliberate off")
		}
	}
	check(f)
	f.restart()
	check(f)
	for _, backup := range []bool{true, false} {
		g := hostCycle(t, f, backup)
		check(g)
		runProfilePoll(g, row{"hostLimits": disabledProfile}, 0, 0)
		if !g.z.manager.HostProfile().ComputeValid || !g.z.manager.HostProfile().CommValid {
			t.Fatal("correction ignored")
		}
		g.restart()
		runProfilePoll(g, row{"hostLimits": fullProfile}, 1, 1)
		if len(telemetryAdmin(g, "").Set) > 0 {
			t.Fatal("restoration re-granted execution")
		}
	}
}

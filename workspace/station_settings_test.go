package workspace

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

func checkStationPatch(t *testing.T, m *Manager, id, raw, mode string, labels map[int]string) StationSettings {
	t.Helper()
	got, err := m.ConfigureStations(id, []byte(raw))
	if err != nil || got.ID != id || got.Mode != mode || got.Labels == nil || !maps.Equal(got.Labels, labels) {
		t.Fatalf("patch %q gave %#v (%v), want mode %q labels %v", raw, got, err, mode, labels)
	}
	return got
}

func TestConfigureStationsBeforeRegistrationAndAfterRemoval(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	// A stopped workspace may have labels but no registered stations.
	saved := checkStationPatch(t, m, w.ID, `{"labels":{"2":" 机房 A-2.0_ "}}`, "single", map[int]string{2: "机房 A-2.0_"})
	saved.Labels[2] = "覆盖副本"
	checkStationPatch(t, m, w.ID, `{"mode":"multi"}`, "multi", map[int]string{2: "机房 A-2.0_"})
	c := pair(t, m, w, "测试")
	if m.UseStation(w.ID, 2) != ErrStation {
		t.Fatal("a label registered a station")
	}
	if _, e := m.RouteStation(c.ID, w.ID, 2); e != ErrStation {
		t.Fatal("unregistered station was dispatchable")
	}
	rows := []Station{{Slot: 1, Label: " 一号 ", Online: true}, {Slot: 2, Label: "临时名称", Online: true}}
	must(t, m.SetStations(w.ID, "multi", rows))
	if rows[1].Label != "临时名称" {
		t.Fatal("mutated caller inventory")
	}
	must(t, m.UseStation(w.ID, 2))
	labels := map[int]string{1: "一号", 2: "机房 A-2.0_"}
	checkStationPatch(t, m, w.ID, `{"mode":null}`, "multi", labels)
	must(t, m.SetStations(w.ID, "single", nil))
	checkStationPatch(t, m, w.ID, `{"labels":{}}`, "single", labels)
	if _, e := m.SelectStation(w.ID, 0); e != ErrStation {
		t.Fatal("removed rows remained routable", e)
	}
	must(t, m.SetStations(w.ID, "multi", []Station{{Slot: 1, Online: true}, {Slot: 2, Online: true}}))
	if s, e := m.RouteStation(c.ID, w.ID, 0); e != nil || s.Slot != 2 || s.Label != labels[2] {
		t.Fatal("preferred slot lost", s, e)
	}
	if s, e := m.RouteStation(c.ID, w.ID, 1); e != nil || s.Label != labels[1] {
		t.Fatal("initial label lost", s, e)
	}
	checkStationPatch(t, m, w.ID, `{"labels":{"1":"","2":"  ","3":""}}`, "multi", map[int]string{1: "", 2: "", 3: ""})
	checkStationPatch(t, m, w.ID, `{"mode":null,"labels":{}}`, "multi", map[int]string{})
	if s, e := m.SelectStation(w.ID, 2); e != nil || s.Label != "" {
		t.Fatal(s, e)
	}
	must(t, m.SetStations(w.ID, "single", []Station{{Slot: 2, Label: "新登记", Online: true}}))
	if s, e := m.SelectStation(w.ID, 2); e != nil || s.Label != "新登记" {
		t.Fatal("empty override survived clear", s, e)
	}
}

func TestConfigureStationsRetainsJobsAndReadiness(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "测试")
	rows := []Station{{Slot: 1, Online: true, Paused: true}, {Slot: 2, Online: true, Jobs: []string{"running", "queued"}}, {Slot: 3, Online: true, Expired: true}}
	must(t, m.SetStations(w.ID, "multi", rows))
	must(t, m.UseStation(w.ID, 2))
	expected := map[int]string{1: "停用", 2: "选中", 3: "到期"}
	checkStationPatch(t, m, w.ID, `{"mode":"single","labels":{"1":"停用","2":"选中","3":"到期"}}`, "single", expected)
	if e := m.UseStation(w.ID, 1); e != ErrState {
		t.Fatal("pending jobs forgotten", e)
	}
	if _, e := m.SelectStation(w.ID, 3); e != ErrStation {
		t.Fatal("single station limit lost", e)
	}
	must(t, m.SetStationMode(w.ID, "multi"))
	checkStationPatch(t, m, w.ID, `{"mode":null}`, "multi", expected)
	s, e := m.RouteStation(c.ID, w.ID, 0)
	if e != nil || s.Slot != 2 || s.Label != "选中" || !slices.Equal(s.Jobs, rows[1].Jobs) {
		t.Fatal(s, e)
	}
	for _, n := range []int{1, 3} {
		s, e := m.SelectStation(w.ID, n)
		if e != nil || s.Label != expected[n] || s.Ready() {
			t.Fatal(s, e)
		}
		if _, e = m.RouteStation(c.ID, w.ID, n); e != ErrStation {
			t.Fatal("renaming revived an unavailable slot", n, e)
		}
	}
	got := checkStationPatch(t, m, w.ID, `{"labels":{"2":"改名"}}`, "multi", map[int]string{1: "停用", 2: "改名", 3: "到期"})
	raw, e := json.Marshal(got)
	if e != nil || string(raw) != `{"id":"`+w.ID+`","mode":"multi","labels":{"1":"停用","2":"改名","3":"到期"}}` {
		t.Fatal(string(raw), e)
	}
}

func TestConfigureStationsRejectsInvalidPatchAtomically(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	must(t, m.Start(w.ID))
	must(t, m.SetStations(w.ID, "single", []Station{{Slot: 1, Label: "原有", Online: true}}))
	limit := strings.Repeat("中", 16)
	labels := map[int]string{1: "原有", 2: limit}
	checkStationPatch(t, m, w.ID, `{"labels":{"2":"`+limit+`"}}`, "single", labels)
	for _, bad := range []string{
		"", `null`, `{}`, `[]`, `{"Mode":"multi"}`, `{"mode":""}`, `{"mode":true}`, `{"mode":"auto"}`,
		`{"mode":"multi","mode":null}`, `{"mode":"multi","extra":1}`, `{"mode":"multi"} {}`,
		`{"mode":"multi","labels":null}`, `{"labels":[]}`, `{"labels":{"1":"前","1":"后"}}`, `{"labels":{"1":null}}`,
		`{"labels":{"0":"a"}}`, `{"labels":{"4":"a"}}`, `{"labels":{"01":"a"}}`, `{"labels":{"１":"a"}}`,
		`{"labels":{"":"a"}}`, `{"labels":{"1":true}}`, `{"labels":{"1":"_a"}}`, `{"labels":{"1":"A/B"}}`,
		`{"mode":"multi","labels":{"1":"变更","2":"` + limit + ` "}}`, `{"mode":"multi","labels":{"2":"变更","3":"!"}}`,
		`{"labels":{"1":"A\nB"}}`, `{"labels":{"1":"` + string([]byte{0xff}) + `"}}`, strings.Repeat(" ", 4096) + `{"mode":"multi"}`,
	} {
		v, e := m.ConfigureStations(w.ID, []byte(bad))
		if e != ErrInvalid || v.ID != "" || v.Mode != "" || v.Labels != nil {
			t.Fatal("accepted invalid patch", bad, v, e)
		}
		checkStationPatch(t, m, w.ID, `{"labels":{}}`, "single", labels)
		if s, e := m.SelectStation(w.ID, 1); e != nil || s.Label != "原有" {
			t.Fatal("inventory partially committed", s, e)
		}
	}
}

func TestConfigureStationsWorkspaceBoundary(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	other := create(t, m, CreateRequest{})
	c := create(t, m, CreateRequest{Role: Comm, Target: w.ID, Contact: "测试"})
	patch := []byte(`{"mode":"multi","labels":{"3":"预留"}}`)
	if _, e := m.ConfigureStations("unknown", patch); e != ErrNotFound {
		t.Fatal(e)
	}
	if _, e := m.ConfigureStations(c.ID, patch); e != ErrDenied {
		t.Fatal(e)
	}
	checkStationPatch(t, m, w.ID, string(patch), "multi", map[int]string{3: "预留"})
	checkStationPatch(t, m, other.ID, `{"labels":{}}`, "single", map[int]string{})
	must(t, m.Destroy(w.ID, true))
	if _, e := m.ConfigureStations(w.ID, patch); e != ErrDenied {
		t.Fatal("retired workspace changed", e)
	}
	must(t, m.Destroy(w.ID, false))
	again := create(t, m, CreateRequest{})
	if again.ID != w.ID {
		t.Fatal("expected reusable identifier")
	}
	checkStationPatch(t, m, again.ID, `{"labels":{}}`, "single", map[int]string{})
}

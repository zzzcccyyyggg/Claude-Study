package workspace

import (
	"bytes"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"
)

const fixtureSettings = `{"tiers":["task"],"paused":false,"update_disabled":true,"max_jobs":2,"cpu_percent":35,"memory_mb":1024,"folder_gb":12}`

func makeDesktop(t *testing.T) (*Manager, string, string) {
	t.Helper()
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "联系人")
	must(t, m.SetStations(w.ID, "multi", []Station{{Slot: 1, Online: true}, {Slot: 2, Online: true}}))
	return m, w.ID, c.ID
}
func TestDesktopStationSeparatesGrants(t *testing.T) {
	m, w, c := makeDesktop(t)
	now := time.Unix(1700000000, 0)
	get := func(slot int) DesktopStation {
		t.Helper()
		got, e := m.DesktopStation(w, slot)
		must(t, e)
		return got
	}
	first := get(1)
	if first.Configured || first.Settings.MaxJobs != 4 || !first.Status.Online {
		t.Fatal(first)
	}
	for _, q := range []string{`{"tiers":[]}`, `{"disconnected":true}`, fixtureSettings + `{}`, `{"tiers":null}`} {
		if _, err := m.UpdateDesktop(w, 2, "settings", []byte(q), now); err == nil || get(2).Configured {
			t.Fatal(q)
		}
	}
	if _, err := m.UpdateDesktop(c, 1, "settings", []byte(fixtureSettings), now); err != ErrDenied {
		t.Fatal(err)
	}
	if _, err := m.UpdateDesktop(w, 3, "settings", []byte(fixtureSettings), now); err != ErrStation {
		t.Fatal(err)
	}
	cfg, e := m.UpdateDesktop(w, 2, "settings", []byte(fixtureSettings), now)
	must(t, e)
	cfg.Settings.Tiers[0] = "native"
	cfg.Status.Allowed[0] = "script"
	if !slices.Equal(get(2).Status.Effective, []string{"task"}) || !reflect.DeepEqual(first, get(1)) {
		t.Fatal("aliased local settings")
	}
	none := bytes.Replace([]byte(fixtureSettings), []byte(`["task"]`), []byte("[]"), 1)
	cfg, e = m.UpdateDesktop(w, 2, "settings", none, now)
	must(t, e)
	if !cfg.Status.Online || cfg.Status.Paused || cfg.Status.Mine == nil || len(cfg.Status.Effective) != 0 || m.CanCollectStationJob(c, w, 2) {
		t.Fatal(cfg)
	}
	if _, e = m.RouteStation(c, w, 2); e != ErrStation {
		t.Fatal(e)
	}
	if s, e := m.RouteStation(c, w, 0); e != nil || s.Slot != 1 {
		t.Fatal(s, e)
	}
	_, e = m.SetComputeTiers(w, []byte(`{"tiers":[]}`))
	must(t, e)
	cfg, e = m.UpdateDesktop(w, 2, "settings", []byte(fixtureSettings), now)
	must(t, e)
	if len(cfg.Status.Effective) != 0 || m.CanCollectStationJob(c, w, 2) {
		t.Fatal("local save granted server permissions")
	}
	_, e = m.SetComputeTiers(w, []byte(`{"tiers":["task"]}`))
	must(t, e)
	if !m.CanCollectStationJob(c, w, 2) {
		t.Fatal("grant not restored")
	}
}
func TestDesktopStationRejoinAndRemoval(t *testing.T) {
	m, w, c := makeDesktop(t)
	now := time.Unix(1700000000, 0)
	settings := bytes.Replace([]byte(fixtureSettings), []byte("false"), []byte("true"), 1)
	_, e := m.UpdateDesktop(w, 2, "settings", settings, now)
	must(t, e)
	confirm := func() {
		mode, rows, err := m.StationInventory(w)
		must(t, err)
		rows[1].Online, rows[1].Paused = true, false
		must(t, m.SetStations(w, mode, rows))
	}
	confirm()
	s, e := m.ComputeStatus(w)
	must(t, e)
	if !s.Stations[1].Paused || len(s.Stations[1].Effective) != 0 {
		t.Fatal(s)
	}
	_, e = m.UpdateDesktop(w, 2, "settings", []byte(fixtureSettings), now)
	must(t, e)
	for _, v := range []string{"true", "false"} {
		cfg, e := m.UpdateDesktop(w, 2, "connection", []byte(`{"disconnected":`+v+"}"), now)
		must(t, e)
		if cfg.Status.Online || len(cfg.Status.Allowed) > 0 || !cfg.Status.Paired || m.CanCollectStationJob(c, w, 2) {
			t.Fatal(cfg)
		}
		confirm()
		if m.CanCollectStationJob(c, w, 2) != (v == "false") {
			t.Fatal("wrong confirmation state")
		}
	}
	_, e = m.DisconnectStation(w, []byte(`{"slot":2}`))
	must(t, e)
	must(t, m.SetStations(w, "multi", []Station{{Slot: 2, Online: true}}))
	cfg, e := m.DesktopStation(w, 2)
	must(t, e)
	if cfg.Configured || cfg.Settings.UpdateDisabled {
		t.Fatal("old computer settings leaked")
	}
}
func TestDesktopStationDirectory(t *testing.T) {
	m, w, c := makeDesktop(t)
	before, e := m.NativeStations(w)
	must(t, e)
	none := bytes.Replace([]byte(fixtureSettings), []byte(`["task"]`), []byte("[]"), 1)
	want, e := m.UpdateDesktop(w, 2, "settings", none, time.Time{})
	must(t, e)
	after, e := m.NativeStations(w)
	must(t, e)
	for k, v := range before {
		if k != stationsLocal && !bytes.Equal(v, after[k]) {
			t.Fatal("nonlocal file changed", k)
		}
	}
	must(t, m.LoadNativeStations(w, before))
	if !m.CanCollectStationJob(c, w, 2) {
		t.Fatal("preference leaked into earlier import")
	}
	must(t, m.LoadNativeStations(w, after))
	for _, key := range []string{`"tiers":["native"]`, `"tiers":["task","task"]`, `"tiers":null`, `"tiers":[],"other":true`, `"tiers":[],"disconnected":true`, `"tiers":[],"max_jobs":1`} {
		corrupt := maps.Clone(after)
		corrupt[stationsLocal] = bytes.Replace(after[stationsLocal], []byte(`"tiers":[]`), []byte(key), 1)
		if e = m.LoadNativeStations(w, corrupt); e == nil {
			t.Fatal(key)
		}
		got, e := m.DesktopStation(w, 2)
		must(t, e)
		if !reflect.DeepEqual(want, got) || m.CanCollectStationJob(c, w, 2) {
			t.Fatal(got)
		}
	}
}

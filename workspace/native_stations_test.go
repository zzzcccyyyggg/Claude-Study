package workspace

import (
	"bytes"
	"maps"
	"reflect"
	"testing"
	"time"
)

func TestNativeStationsRoundTrip(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c := pair(t, m, w, "测试")
	now := time.Unix(1700000000, 0).UTC()
	must(t, m.SetStations(w.ID, "multi", []Station{
		{Slot: 3, Label: "三号", Online: true, Paused: true, Jobs: []string{"running", "queued"}},
		{Slot: 1, Label: "一号", Online: true},
	}))
	_, e := m.ConfigureStations(w.ID, []byte(`{"labels":{"2":"保留位置"}}`))
	must(t, e)
	_, e = m.RenewStation(w.ID, []byte(`{"slot":1,"days":1}`), now)
	must(t, e)
	must(t, m.UseStation(w.ID, 3))
	expected, _ := m.ComputeStatus(w.ID)
	files, e := m.NativeStations(w.ID)
	must(t, e)
	if len(files) != 5 || string(files[stationsChoice]) != "3\n" || bytes.Contains(files[stationsPublished], []byte("保留位置")) {
		t.Fatal(files)
	}
	if _, e = m.NativeStations(c.ID); e != ErrDenied {
		t.Fatal("comm export")
	}
	if e = m.LoadNativeStations(c.ID, files); e != ErrDenied {
		t.Fatal("comm import")
	}
	if e = m.LoadNativeStations("absent", files); e != ErrNotFound {
		t.Fatal("missing workspace")
	}
	must(t, m.SetStations(w.ID, "single", nil))
	must(t, m.LoadNativeStations(w.ID, files))
	got, _ := m.ComputeStatus(w.ID)
	if !reflect.DeepEqual(got, expected) {
		t.Fatal(got, expected)
	}
	if _, e = m.RouteStation(c.ID, w.ID, 0); e != ErrStation {
		t.Fatal("paused station accepted")
	}
	s, e := m.SelectStation(w.ID, 0)
	if e != nil || s.Slot != 3 || !s.Online || !s.Paused || len(s.Jobs) != 2 {
		t.Fatal(s, e)
	}
	fresh, _ := m.NativeStations(w.ID)
	if !reflect.DeepEqual(files, fresh) {
		t.Fatal("round trip changed data")
	}
	files[stationsChoice][0] = '1'
	if s, _ = m.SelectStation(w.ID, 0); s.Slot != 3 {
		t.Fatal("input alias")
	}
	must(t, m.SetStationMode(w.ID, "single"))
	if m.UseStation(w.ID, 1) != ErrState {
		t.Fatal("busy switch")
	}
	must(t, m.SetStationMode(w.ID, "multi"))
	m.ExpireStations(now.Add(24*time.Hour - time.Nanosecond))
	if _, e = m.RouteStation(c.ID, w.ID, 1); e != nil {
		t.Fatal(e)
	}
	m.ExpireStations(now.Add(24 * time.Hour))
	if _, e = m.RouteStation(c.ID, w.ID, 1); e != ErrStation {
		t.Fatal("expired station accepted")
	}
}

func TestNativeStationsEmptyRevokedAndFallback(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	empty, e := m.NativeStations(w.ID)
	if e != nil || len(empty) != 3 {
		t.Fatal(e, empty)
	}
	must(t, m.LoadNativeStations(w.ID, empty))
	c := pair(t, m, w, "合成")
	must(t, m.SetStations(w.ID, "multi", []Station{{Slot: 3, Online: true}}))
	must(t, m.UseStation(w.ID, 3))
	must(t, m.SetStations(w.ID, "single", []Station{{Slot: 2, Online: true}}))
	_, e = m.SetComputeTiers(w.ID, []byte(`{"tiers":[]}`))
	must(t, e)
	must(t, m.Stop(w.ID))
	files, e := m.NativeStations(w.ID)
	must(t, e)
	if string(files[stationsChoice]) != "3\n" {
		t.Fatal("preference overwritten")
	}
	must(t, m.LoadNativeStations(w.ID, files))
	must(t, m.Start(w.ID))
	s, e := m.SelectStation(w.ID, 0)
	if e != nil || s.Slot != 2 {
		t.Fatal("fallback", s, e)
	}
	if _, e = m.RouteStation(c.ID, w.ID, 0); e != ErrStation {
		t.Fatal("grant restored inadvertently")
	}
	must(t, m.SetStations(w.ID, "multi", []Station{{Slot: 2, Online: true}, {Slot: 3, Expired: true, Paused: true}}))
	s, e = m.SelectStation(w.ID, 0)
	if e != nil || s.Slot != 3 {
		t.Fatal("stale preference lost", s, e)
	}
	f, e := m.NativeStations(w.ID)
	must(t, e)
	must(t, m.LoadNativeStations(w.ID, f))
	if s, _ = m.SelectStation(w.ID, 0); s.Online || !s.Paused || !s.Expired {
		t.Fatal(s)
	}
	if _, e = m.RouteStation(c.ID, w.ID, 2); e != ErrStation {
		t.Fatal("re-register grants")
	}
	must(t, m.LoadNativeStations(w.ID, map[string][]byte{stationsPublished: f[stationsPublished]}))
	if s, _ = m.SelectStation(w.ID, 0); s.Online || s.Slot != 2 {
		t.Fatal("implicit online", s)
	}
	must(t, m.SetStations(w.ID, "multi", []Station{{Slot: 2, Online: true}}))
	if _, e = m.RouteStation(c.ID, w.ID, 2); e != ErrStation {
		t.Fatal("inventory implied a grant")
	}
}

func TestNativeStationsRegistryOnly(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	raw := []byte(`{"mode":"multi","slots":{"2":{"label":"二号","expires":"2030-03-01T12:30:00Z"}}}` + "\n")
	must(t, m.LoadNativeStations(w.ID, map[string][]byte{stationsRegistry: raw}))
	must(t, m.LoadNativeStations(w.ID, map[string][]byte{"other": nil}))
	files, e := m.NativeStations(w.ID)
	must(t, e)
	mode, stations, e := m.StationInventory(w.ID)
	if e != nil || mode != "multi" || len(stations) != 0 || !bytes.Equal(files[stationsRegistry], raw) {
		t.Fatal(mode, stations, e)
	}
}

func TestNativeStationsRejectAtomically(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	must(t, m.SetStations(w.ID, "single", []Station{{Slot: 1, Online: true}}))
	original, _ := m.NativeStations(w.ID)
	cases := map[string][]string{
		stationsPublished: {
			`{"v":1,"mode":"single","max":3,"stations":[{"slot":1,"label":"","expires":null,"expired":null}]}`,
			`{"v":1,"mode":"multi","max":3,"stations":[]}`,
			`{"v":1,"mode":"single","max":3,"stations":[{"slot":1,"label":"","expires":null,"expired":true},{"slot":1,"label":"","expires":null,"expired":false}]}`,
		},
		stationsLocal:          {`{"v":1,"stations":[]}`, `{"v":1,"stations":[{"slot":1,"online":false,"paused":true,"jobs":["not-a-phase"]}]}`},
		stationsPolicy:         {`{"server":["task"],"set":["native"]}`, `{"server":[],"set":["task"]}`, `{"server":["task"],"set":[],"set":["task"]}`},
		stationsRegistry:       {`{"mode":"single","slots":{"1":{"label":"不同"}}}`, `{"mode":"single","slots":{"3":{"expires":"2030-02-30T10:11:12Z"}}}`, `{"mode":"single","slots":{"3":{"label":"token"}}}`},
		stationsChoice:         {"0", "4", "2\n1", "01", "2not-valid"},
		"compute/unknown.json": {"{}"},
	}
	for key, values := range cases {
		for i, value := range values {
			f := maps.Clone(original)
			f[key] = []byte(value)
			if m.LoadNativeStations(w.ID, f) == nil {
				t.Fatal(key, i)
			}
			saved, e := m.NativeStations(w.ID)
			if e != nil || !reflect.DeepEqual(saved, original) {
				t.Fatal("partial write", key, i)
			}
		}
	}
}

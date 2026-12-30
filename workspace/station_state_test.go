package workspace

import (
	"bytes"
	"reflect"
	"testing"
	"time"
)

func TestStationStateMetadata(t *testing.T) {
	now := time.Unix(1700000000, 0)
	raw := []byte(`{"mode":"bad","slots":{"1":{"label":"\u001c 合成 1 \u001f","expires":"2023-11-14T22:13:20Z"},"2":{"label":"二号","expires":"2023-02-29T00:00:00Z"},"3":{"label":41,"expires":"2023-11-14T22:13:21Z"},"4":{"label":"忽略"}}}`)
	got, e := ReadStationState(raw, []int{3, 1, 3}, 1, now)
	must(t, e)
	const registry = `{"mode": "single", "slots": {"1": {"expires": "2023-11-14T22:13:20Z", "label": "合成 1"}, "2": {"label": "二号"}, "3": {"expires": "2023-11-14T22:13:21Z"}}}`
	const published = `{"max": 1, "mode": "single", "stations": [{"expired": true, "expires": "2023-11-14T22:13:20Z", "label": "合成 1", "slot": 1}, {"expired": false, "expires": "2023-11-14T22:13:21Z", "label": "", "slot": 3}], "v": 1}`
	if string(got.Registry()) != registry+"\n" || string(got.Published()) != published+"\n" {
		t.Fatalf("%s %s", got.Registry(), got.Published())
	}
	for _, bad := range []string{"", "{", "null", "[]", "false", `{"mode":null,"slots":{"1":{"label":"甲/乙"}}}`} {
		s, e := ReadStationState([]byte(bad), nil, 2, now)
		must(t, e)
		if string(s.Registry()) != `{"mode": "single", "slots": {}}`+"\n" {
			t.Fatal(string(s.Registry()))
		}
	}
	if _, e := ReadStationState([]byte(`{"slots":{"2":{"label":"示例密码"}}}`), nil, 1, now); e != ErrDenied {
		t.Fatal("private label accepted", e)
	}
	for _, slot := range []int{-1, 0, 4} {
		if _, e := ReadStationState(nil, []int{slot}, 2, now); e != ErrInvalid {
			t.Fatal(slot, e)
		}
		if _, e := ReadStationState(nil, nil, slot, now); e != ErrInvalid {
			t.Fatal(slot, e)
		}
	}
	if _, e := ReadStationState(bytes.Repeat([]byte{' '}, (32<<10)+1), nil, 1, now); e != ErrInvalid {
		t.Fatal(e)
	}
}

func TestStationStatePublication(t *testing.T) {
	state, e := ReadStationState([]byte(`{"mode":"multi","slots":{"1":{"label":"测试甲"}}}`), []int{1}, 2, time.Unix(100, 0))
	must(t, e)
	run := ManagedEntry{Name: "run", Kind: "dir"}
	old := ManagedEntry{Name: stationRunFile, Kind: "file", Data: []byte("old"), Mode: 0600}
	for _, tc := range []struct {
		name      string
		entries   []ManagedEntry
		group     int
		wantError error
		changed   bool
	}{
		{"fresh", []ManagedEntry{run}, 42, nil, true},
		{"no-runtime", nil, 42, nil, false},
		{"missing-group", []ManagedEntry{run, old}, 0, nil, false},
		{"unknown-group", []ManagedEntry{run, old}, -1, nil, false},
		{"already-published", []ManagedEntry{run, {Name: stationRunFile, Kind: "file", Mode: 0600, Data: state.Published()}}, 42, nil, false},
		{"unreadable", []ManagedEntry{run, {Name: stationRunFile, Kind: "file", Unreadable: true, Data: state.Published()}}, 42, nil, true},
		{"link", []ManagedEntry{run, {Name: stationRunFile, Kind: "link"}}, 42, nil, false},
		{"denied", []ManagedEntry{run, {Name: stationRunFile, Kind: "file", Blocked: true}}, 42, nil, false},
		{"registry-dir", []ManagedEntry{run, old, {Name: "compute", Kind: "dir", Blocked: true}}, 42, ErrManagedIO, false},
		{"registry-file", []ManagedEntry{run, old, {Name: "compute", Kind: "dir"}, {Name: stationsRegistry, Kind: "file", Blocked: true}}, 42, ErrManagedIO, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files, e := NewManagedFiles(tc.entries)
			must(t, e)
			prev, _ := files.Entry(stationRunFile)
			original, _ := files.Entry(stationsRegistry)
			got, e := state.Save(files, tc.group)
			if got != tc.changed || e != tc.wantError {
				t.Fatal(got, e)
			}
			reg, _ := files.Entry(stationsRegistry)
			pub, _ := files.Entry(stationRunFile)
			if tc.wantError == nil {
				if reg.Mode != 0644 || reg.Owner != 0 || !bytes.Equal(reg.Data, state.Registry()) {
					t.Fatal(reg)
				}
			} else if !reflect.DeepEqual(reg, original) {
				t.Fatal("registry modified")
			}
			if got {
				if pub.Mode != 0640 || pub.Owner != 0 || pub.Group != tc.group || !bytes.Equal(pub.Data, state.Published()) {
					t.Fatal(pub)
				}
				if changed, e := state.Publish(files, tc.group+1); e != nil || changed {
					t.Fatal("replaced identical publication")
				}
				if again, _ := files.Entry(stationRunFile); again.Group != tc.group {
					t.Fatal("reassigned unchanged file")
				}
			} else if !reflect.DeepEqual(pub, prev) {
				t.Fatal("unexpected publication")
			}
		})
	}
}

func TestStationStateRenewalAndReplay(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	must(t, m.SetStations(id, "single", []Station{{Slot: 1, Online: true, Label: "样本"}}))
	now := time.Date(2024, 2, 28, 14, 23, 12, 999999999, time.FixedZone("test", 8*3600))
	_, e := m.RenewStation(id, []byte(`{"slot":1,"days":1}`), now)
	must(t, e)
	expires := now.Truncate(time.Second).Add(24 * time.Hour)
	archive, e := m.NativeStations(id)
	must(t, e)
	if string(archive[stationsRegistry]) != `{"mode":"single","slots":{"1":{"label":"样本","expires":"2024-02-29T06:23:12Z"}}}`+"\n" ||
		string(archive[stationsPublished]) != `{"max":3,"mode":"single","stations":[{"slot":1,"label":"样本","expires":"2024-02-29T06:23:12Z","expired":false}],"v":1}`+"\n" {
		t.Fatal("historical encoding changed")
	}
	files, e := NewManagedFiles([]ManagedEntry{{Name: "run", Kind: "dir"}})
	must(t, e)
	for i, d := range []time.Duration{-time.Nanosecond, 0, time.Second} {
		snapshot, e := m.StationState(id, expires.Add(d))
		must(t, e)
		if got, e := snapshot.Publish(files, 100); e != nil || got != (i < 2) {
			t.Fatal(i, got, e)
		}
		if b, _ := files.Entry(stationRunFile); bytes.Contains(b.Data, []byte(`"expired": true`)) != (d >= 0) {
			t.Fatal(string(b.Data))
		}
	}
	snapshot, e := m.StationState(id, expires)
	must(t, e)
	if again, e := m.NativeStations(id); e != nil || !reflect.DeepEqual(archive, again) {
		t.Fatal("read-only clock changed archive")
	}
	m.ExpireStations(expires)
	_, e = m.RenewStation(id, []byte(`{"slot":1,"days":0}`), expires)
	must(t, e)
	long, e := m.StationState(id, expires)
	must(t, e)
	if !bytes.Contains(long.Published(), []byte(`"expires": null`)) || bytes.Contains(long.Registry(), []byte("expires")) || !bytes.Contains(snapshot.Registry(), []byte("expires")) {
		t.Fatal("renewal lost snapshot boundary")
	}
	must(t, m.LoadNativeStations(id, archive))
	again, e := m.NativeStations(id)
	must(t, e)
	if !reflect.DeepEqual(archive, again) {
		t.Fatal("legacy inventory failed to round trip")
	}
	if _, e = m.StationState("missing", now); e != ErrNotFound {
		t.Fatal(e)
	}
}

func TestStationStateWaitingOverLimit(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	must(t, m.SetStations(id, "single", []Station{{Slot: 2}}))
	_, e := m.ConfigureStations(id, []byte(`{"labels":{"3":"空位"}}`))
	must(t, e)
	_, e = m.LoadHostProfile([]byte("COMPUTE=task\nCOMPUTE_STATIONS=1\n"))
	must(t, e)
	now := time.Unix(1700000000, 0)
	fixture := TelemetryFixture{Slots: []TelemetryObservation{{Slot: 3, Pending: &TelemetryOffer{Expires: "2023-11-14T22:13:21Z", Matched: true}}}}
	old, e := m.ComputeTelemetry(id, now, fixture)
	must(t, e)
	if len(old.Stations) != 2 {
		t.Fatal("legacy row count changed")
	}
	fresh, e := m.ComputeTelemetryAllSlots(id, now, fixture)
	must(t, e)
	if len(fresh.Stations) != 3 || fresh.Waiting || !fresh.Stations[2].Waiting || fresh.Stations[2].Paired || fresh.Stations[2].Label != "空位" {
		t.Fatal(fresh)
	}
	expired, e := m.ComputeTelemetryAllSlots(id, now.Add(time.Second), fixture)
	must(t, e)
	if len(expired.Stations) != 2 {
		t.Fatal("expired waiting row retained")
	}
	fixture.MaxStations = 3
	expired, e = m.ComputeTelemetryAllSlots(id, now.Add(time.Second), fixture)
	must(t, e)
	if len(expired.Stations) != 3 || expired.Stations[2].Waiting || expired.Stations[2].Pending == nil || !expired.Stations[2].Pending.Expired {
		t.Fatal("missing observed high slot")
	}
	if e := m.SetStations(id, "single", []Station{{Slot: 3}}); e != ErrDenied {
		t.Fatal("observation enabled a new registration")
	}
}

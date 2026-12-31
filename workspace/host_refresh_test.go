package workspace

import (
	"bytes"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"
)

func refreshProfile(t *testing.T, text string) HostProfile {
	t.Helper()
	f, err := ParseHostProfile([]byte(text))
	must(t, err)
	return f
}

func applyRefresh(t *testing.T, m *Manager, f HostProfile, count int, pending bool, blocked ...string) {
	t.Helper()
	n, err := m.RefreshHostProfile(f, blocked)
	if err != nil || n != count || m.HostRefreshPending() != pending || m.HostProfile() != f ||
		!bytes.Equal(m.NativeLimits(), f.LimitsText()) {
		t.Fatal("refresh", f, blocked, n, err, m.HostRefreshPending(), m.HostProfile(), string(m.NativeLimits()))
	}
}

func refreshFiles(t *testing.T, m *Manager, id string) map[string][]byte {
	t.Helper()
	files, err := m.NativeStations(id)
	must(t, err)
	return files
}

func TestHostRefreshPolicies(t *testing.T) {
	m := New()
	one, two := create(t, m, CreateRequest{}).ID, create(t, m, CreateRequest{}).ID
	empty := create(t, m, CreateRequest{}).ID
	for _, id := range []string{one, two} {
		must(t, m.SetStations(id, "multi", []Station{{Slot: 2, Label: "二号", Online: true}}))
	}
	both := refreshProfile(t, "COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=3")
	group := refreshProfile(t, "COMM=group\nCOMPUTE=task\nCOMPUTE_STATIONS=1")
	off := refreshProfile(t, "COMM=off\nCOMPUTE=off\nCOMPUTE_STATIONS=1")
	applyRefresh(t, m, both, 0, false)
	applyRefresh(t, m, group, 2, false)
	applyRefresh(t, m, group, 0, false)
	before := refreshFiles(t, m, two)
	if !bytes.Contains(before[stationsPublished], []byte(`"max":1`)) || !bytes.Contains(before[stationsPublished], []byte(`"slot":2`)) {
		t.Fatal(string(before[stationsPublished]))
	}
	applyRefresh(t, m, off, 1, true, two)
	partial := refreshFiles(t, m, two)
	if !bytes.Equal(partial[stationsPolicy], before[stationsPolicy]) || !bytes.Equal(partial[stationsPublished], before[stationsPublished]) ||
		string(refreshFiles(t, m, one)[stationsPolicy]) != "{\"server\":[],\"set\":[]}\n" {
		t.Fatal("failure overwrote prior policy or suppressed other writes")
	}
	applyRefresh(t, m, off, 0, true, two)
	applyRefresh(t, m, off, 1, false)
	applyRefresh(t, m, off, 0, false)
	applyRefresh(t, m, both, 2, false)
	applyRefresh(t, m, both, 0, false)
	for _, id := range []string{one, two} {
		view, err := m.ComputeStatus(id)
		must(t, err)
		paired := view.Stations[1]
		if !view.Enabled || !slices.Equal(view.Server, []string{"task"}) || len(view.Set) != 0 ||
			!paired.Paired || !paired.Online || len(paired.Effective) != 0 || paired.Label != "二号" {
			t.Fatal("restoration implicitly granted permissions or lost the existing slot", view)
		}
	}
	if refreshFiles(t, m, empty)[stationsPolicy] != nil {
		t.Fatal("compatibility pass created an unrelated policy")
	}
}

func TestHostRefreshSlotLifecycle(t *testing.T) {
	m, id, comm := makeDesktop(t)
	now := time.Unix(1700000000, 0)
	offer := func(slot string) string {
		q, err := m.IssueStationOffer(id, []byte(`{"slot":`+slot+`,"host":"station.example","stationDays":2}`), now)
		must(t, err)
		return q.PairID
	}
	register := func(pair string) StationRegistration {
		r, err := m.RegisterStation(id, stationRegistrationInput(pair, "qa-device-1"), now)
		must(t, err)
		return r
	}
	second, third := offer("2"), offer("3")
	if got := register(second); !got.Paired || got.Slot != 2 {
		t.Fatal(got)
	}
	_, err := m.SetStationLink(id, 2, second, true)
	must(t, err)
	must(t, m.UseStation(id, 2))
	low := refreshProfile(t, "COMPUTE=task\nCOMPUTE_STATIONS=1")
	high := refreshProfile(t, "COMPUTE=task")
	applyRefresh(t, m, low, 1, false)
	_, err = m.RouteStation(comm, id, 2)
	must(t, err)
	if _, err = m.IssueStationOffer(id, []byte(`{"host":"station.example","slot":2}`), now); err != ErrDenied {
		t.Fatal("over-limit offer", err)
	}
	if got := register(third); got.Code != "unavailable" {
		t.Fatal(got)
	}
	view, err := m.ComputeStatus(id)
	must(t, err)
	if len(view.Stations) != 3 || !view.Stations[1].Paired || view.Stations[1].Expires == nil ||
		!view.Stations[2].Waiting || view.Stations[2].Pending.PairID != third {
		t.Fatal(view)
	}
	files := refreshFiles(t, m, id)
	must(t, m.LoadNativeStations(id, files))
	if got, err := m.SelectStation(id, 0); err != nil || got.Slot != 2 || !got.Online {
		t.Fatal("lost current station after migration", got, err)
	}
	_, err = m.SetStationLink(id, 2, second, false)
	must(t, err)
	if _, err = m.SetStationLink(id, 2, second, true); err != ErrDenied {
		t.Fatal("second station reconnected above the limit", err)
	}
	rows := []Station{{Slot: 1, Online: true}, {Slot: 2, Online: true}}
	if err = m.SetStationsAt(id, "multi", rows, now); err != ErrDenied {
		t.Fatal("inventory bypassed the limit", err)
	}
	applyRefresh(t, m, high, 1, false)
	if got := register(third); !got.Paired || got.Slot != 3 {
		t.Fatal("pending offer was consumed", got)
	}
	_, err = m.SetStationLink(id, 2, second, true)
	must(t, err)
	applyRefresh(t, m, refreshProfile(t, "COMPUTE=off"), 1, false)
	if _, err = m.RouteStation(comm, id, 2); err == nil {
		t.Fatal("disabled task routed")
	}
	applyRefresh(t, m, high, 1, false)
	must(t, m.SetStationsAt(id, "multi", rows, now))
	if _, err = m.RouteStation(comm, id, 2); err != ErrStation {
		t.Fatal("inventory automatically authorized the task", err)
	}
	_, err = m.SetComputeTiers(id, []byte(`{"tiers":["task"]}`))
	must(t, err)
	_, err = m.RouteStation(comm, id, 2)
	must(t, err)
	m.ExpireStations(now.Add(48 * time.Hour))
	if _, err = m.RouteStation(comm, id, 2); err != ErrStation {
		t.Fatal("refresh extended the deadline", err)
	}
}

func TestHostRefreshPendingMigration(t *testing.T) {
	m, id, comm := makeDesktop(t)
	high := m.HostProfile()
	for _, tc := range []struct {
		text    string
		blocked bool
	}{
		{"COMPUTE=task\nCOMPUTE_STATIONS=1", false},
		{"COMPUTE=off\nCOMPUTE_STATIONS=1", true},
	} {
		f := refreshProfile(t, tc.text)
		applyRefresh(t, m, f, 0, true, id)
		files := refreshFiles(t, m, id)
		if !bytes.Contains(files[stationsPublished], []byte(`"max":3`)) ||
			!bytes.Contains(files[stationsLocal], []byte(`"limitsPending":`)) {
			t.Fatal("missing persisted maximum or retry")
		}
		if err := m.LoadNativeStationsV33(id, files); err != ErrInvalid {
			t.Fatal("legacy reader accepted new metadata")
		}
		other := New()
		work := create(t, other, CreateRequest{})
		_, err := other.LoadHostProfile(m.NativeLimits())
		must(t, err)
		must(t, other.LoadNativeStations(work.ID, files))
		if !other.HostRefreshPending() || !reflect.DeepEqual(refreshFiles(t, other, work.ID), files) {
			t.Fatal("ordinary migration lost pending write")
		}
		applyRefresh(t, other, f, 1, false)
		applyRefresh(t, other, f, 0, false)
		if tc.blocked {
			for _, replacement := range []string{`{"task":true}`, `{"task":null}`, `{"task":false,"extra":1}`, `{}`} {
				bad := maps.Clone(files)
				bad[stationsLocal] = bytes.Replace(files[stationsLocal], []byte(`{"task":false}`), []byte(replacement), 1)
				if m.LoadNativeStations(id, bad) == nil || !reflect.DeepEqual(files, refreshFiles(t, m, id)) {
					t.Fatal("unsafe sidecar accepted", replacement)
				}
			}
			applyRefresh(t, m, high, 0, true, id)
			if _, err = m.RouteStation(comm, id, 1); err == nil {
				t.Fatal("old grant became active again while retry pending")
			}
			must(t, m.LoadNativeStations(id, refreshFiles(t, m, id)))
			applyRefresh(t, m, high, 1, false)
			if _, err = m.RouteStation(comm, id, 1); err != ErrStation {
				t.Fatal("migration restored stale authorization", err)
			}
		} else {
			_, err = m.RouteStation(comm, id, 2)
			must(t, err)
			applyRefresh(t, m, high, 0, false)
		}
	}
}

func TestHostRefreshValidation(t *testing.T) {
	m, id, comm := makeDesktop(t)
	gone := create(t, m, CreateRequest{}).ID
	must(t, m.SetStations(gone, "single", []Station{{Slot: 1}}))
	must(t, m.Destroy(gone, false))
	before := m.HostProfile()
	files := refreshFiles(t, m, id)
	low := refreshProfile(t, "COMPUTE=off")
	for _, ids := range [][]string{{id, id}, {comm}, {id, "ws99"}, {gone}, {""}} {
		if _, err := m.RefreshHostProfile(low, ids); err != ErrInvalid {
			t.Fatal(ids, err)
		}
	}
	for _, bad := range []HostProfile{
		{}, {Compute: true, CommValid: true, MaxStations: 1}, {ComputeValid: true, CommValid: true, Private: true, MaxStations: 1},
		{Comm: true, Private: true, ComputeValid: true, MaxStations: 1},
	} {
		if _, err := m.RefreshHostProfile(bad, nil); err != ErrInvalid {
			t.Fatal(bad, err)
		}
	}
	if before != m.HostProfile() || m.HostRefreshPending() || !reflect.DeepEqual(files, refreshFiles(t, m, id)) {
		t.Fatal("invalid refresh changed state")
	}
	applyRefresh(t, m, low, 1, false)
	if _, err := NewWithVMFiles().RefreshHostProfile(low, nil); err != ErrDenied {
		t.Fatal("unbounded fixture accepted an installation profile", err)
	}
}

func TestHostRefreshInterleavedWrites(t *testing.T) {
	m, id, _ := makeDesktop(t)
	f := refreshProfile(t, "COMPUTE=task\nCOMPUTE_STATIONS=1")
	applyRefresh(t, m, f, 0, true, id)
	_, err := m.SetComputeTiers(id, []byte(`{"tiers":[]}`))
	must(t, err)
	after := refreshFiles(t, m, id)
	if !m.HostRefreshPending() || !bytes.Contains(after[stationsPublished], []byte(`"max":3`)) ||
		!bytes.Contains(after[stationsPolicy], []byte(`"set":[]`)) {
		t.Fatal("set consumed a pending publication")
	}
	_, err = m.RenewStation(id, []byte(`{"slot":1,"days":0}`), time.Unix(1700000000, 0))
	must(t, err)
	applyRefresh(t, m, f, 0, false)
	off := refreshProfile(t, "COMPUTE=off")
	applyRefresh(t, m, off, 0, true, id)
	_, err = m.DisconnectStation(id, nil)
	must(t, err)
	after = refreshFiles(t, m, id)
	if !m.HostRefreshPending() || !bytes.Contains(after[stationsPublished], []byte(`"max":3`)) ||
		!bytes.Contains(after[stationsPolicy], []byte(`"server":["task"]`)) {
		t.Fatal("metadata incorrectly completed a policy write")
	}
	must(t, m.LoadNativeStations(id, after))
	applyRefresh(t, m, off, 1, false)
}

func TestHostRefreshMissingPolicyAndLegacy(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	now := time.Unix(1700000000, 0)
	request := []byte(`{"host":"station.example","slot":2}`)
	_, err := m.IssueStationOfferV33(id, request, now)
	must(t, err)
	old := refreshFiles(t, m, id)
	if old[stationsPolicy] != nil {
		t.Fatal("legacy offer created a policy")
	}
	must(t, m.LoadNativeStationsV33(id, old))
	if !reflect.DeepEqual(old, refreshFiles(t, m, id)) {
		t.Fatal("legacy roundtrip")
	}
	_, err = m.IssueStationOffer(id, request, now)
	must(t, err)
	if string(refreshFiles(t, m, id)[stationsPolicy]) != "{\"server\":[\"task\"],\"set\":[]}\n" {
		t.Fatal("first offer lacked explicit empty policy")
	}
	raw := map[string][]byte{stationsPublished: []byte(`{"v":1,"mode":"multi","max":3,"stations":[{"slot":2,"label":"","expires":null,"expired":false}]}`)}
	must(t, m.LoadNativeStations(id, raw))
	applyRefresh(t, m, refreshProfile(t, "COMPUTE=off"), 0, false)
	applyRefresh(t, m, refreshProfile(t, "COMPUTE=task"), 0, false)
	must(t, m.SetStations(id, "multi", []Station{{Slot: 2, Online: true}}))
	status, err := m.ComputeStatus(id)
	if err != nil || len(status.Stations[1].Effective) != 0 || refreshFiles(t, m, id)[stationsPolicy] != nil {
		t.Fatal("policy appeared on an unmanaged inventory", status, err)
	}
}

func TestHostRefreshLegacyOfferAndEmptyRemoval(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	now := time.Unix(1700000000, 0)
	_, err := m.IssueStationOfferV33(id, []byte(`{"host":"station.example","slot":2}`), now)
	must(t, err)
	files := refreshFiles(t, m, id)
	rows := []Station{{Slot: 2, Online: true}}
	must(t, m.SetStationsAtV33(id, "multi", rows, now))
	legacy, err := m.ComputeStatus(id)
	must(t, err)
	if len(legacy.Set) != 1 {
		t.Fatal("old inventory replay changed", legacy)
	}
	for _, load := range []func(string, map[string][]byte) error{m.LoadNativeStationsV33, m.LoadNativeStations} {
		must(t, load(id, files))
		must(t, m.SetStationsAt(id, "multi", rows, now))
		view, err := m.ComputeStatus(id)
		must(t, err)
		if !view.Stations[1].Paired || len(view.Set) != 0 || len(view.Stations[1].Effective) != 0 {
			t.Fatal("upgrade authorized an old offer", view)
		}
	}
	empty := create(t, m, CreateRequest{}).ID
	applyRefresh(t, m, refreshProfile(t, "COMPUTE=off"), 1, false)
	_, err = m.DisconnectStation(empty, nil)
	must(t, err)
	saved := refreshFiles(t, m, empty)
	if saved[stationsPolicy] != nil {
		t.Fatal("remove on untouched installation created a policy")
	}
	must(t, m.LoadNativeStations(empty, saved))
	_, err = m.DisconnectStationV33(empty, nil)
	must(t, err)
	if refreshFiles(t, m, empty)[stationsPolicy] == nil {
		t.Fatal("legacy remove lost its empty grant")
	}
}

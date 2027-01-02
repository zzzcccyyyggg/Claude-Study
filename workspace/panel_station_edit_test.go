package workspace

import (
	"bytes"
	"reflect"
	"testing"
	"time"
)

func TestPanelStationEditAtomic(t *testing.T) {
	m, work, comm := makeDesktop(t)
	now := time.Unix(1700000000, 0)
	guard, ok := m.PanelStationSnapshot(work, 2)
	if !ok {
		t.Fatal("missing precondition")
	}
	if _, ok := m.PanelStationSnapshot(comm, 2); ok {
		t.Fatal("communication area got an edit snapshot")
	}
	for _, n := range []int{0, 3, 4} {
		if _, ok := m.PanelStationSnapshot(work, n); ok {
			t.Fatal("invalid or unpaired station", n)
		}
	}
	// A failed validation cannot spend the expected version.
	if _, err := m.UpdateDesktopIfCurrent(work, 2, "settings", []byte("{}"), now, &guard); err != ErrInvalid {
		t.Fatal(err)
	}
	first, _ := m.PanelStationSnapshot(work, 1)
	payload := bytes.Replace([]byte(fixtureSettings), []byte(`["task"]`), []byte("[]"), 1)
	ready := make(chan struct{})
	out := make(chan error, 2)
	for range 2 {
		go func() {
			<-ready
			_, err := m.UpdateDesktopIfCurrent(work, 2, "settings", payload, now, &guard)
			out <- err
		}()
	}
	close(ready)
	a, b := <-out, <-out
	if !(a == nil && b == ErrStaleStation || b == nil && a == ErrStaleStation) {
		t.Fatal("exactly one edit should succeed", a, b)
	}
	stillFirst, _ := m.PanelStationSnapshot(work, 1)
	if !first.Same(stillFirst) || !m.CanCollectStationJob(comm, work, 1) || m.CanCollectStationJob(comm, work, 2) {
		t.Fatal("a second station's refusal changed another station")
	}
	if _, err := m.UpdateDesktopIfCurrent(work, 2, "settings", []byte(fixtureSettings), now, &guard); err != ErrStaleStation {
		t.Fatal("old form restored permission", err)
	}
	if _, err := m.UpdateDesktopIfCurrent(work, 2, "connection", []byte(`{"disconnected":true}`), now, &first); err != ErrStaleStation {
		t.Fatal("a neighboring station's precondition was accepted", err)
	}
}

func TestPanelStationEditReplacement(t *testing.T) {
	m, work, _ := makeDesktop(t)
	now := time.Unix(1700000000, 0)
	get := func() PanelStationEdit {
		t.Helper()
		v, ok := m.PanelStationSnapshot(work, 2)
		if !ok {
			t.Fatal("expected paired station")
		}
		return v
	}
	stale := func(old PanelStationEdit) {
		t.Helper()
		d, err := m.DesktopStation(work, 2)
		must(t, err)
		if !old.Matches(d) || old.Same(get()) {
			t.Fatal("identical settings must not conceal a changed allocation")
		}
		before, err := m.NativeStations(work)
		must(t, err)
		if _, err := m.UpdateDesktopIfCurrent(work, 2, "settings", []byte(fixtureSettings), now, &old); err != ErrStaleStation {
			t.Fatal("late settings accepted", err)
		}
		after, err := m.NativeStations(work)
		must(t, err)
		if !reflect.DeepEqual(before, after) {
			t.Fatal("late edit changed native data")
		}
	}
	old := get()
	must(t, m.UseStation(work, 2))
	must(t, m.UseStation(work, 1))
	stale(old)
	old = get()
	_, err := m.SetComputeTiers(work, []byte(`{"tiers":[]}`))
	must(t, err)
	_, err = m.SetComputeTiers(work, []byte(`{"tiers":["task"]}`))
	must(t, err)
	stale(old)
	old = get()
	_, err = m.RenewStation(work, []byte(`{"slot":2,"days":1}`), now)
	must(t, err)
	m.ExpireStations(now.Add(25 * time.Hour))
	_, err = m.RenewStation(work, []byte(`{"slot":2,"days":0}`), now.Add(25*time.Hour))
	must(t, err)
	stale(old)
	old = get()
	// A regular fixture has no registration ID. Removing and adding the
	// same number from the inventory still means a new station.
	mode, rows, err := m.StationInventory(work)
	must(t, err)
	must(t, m.SetStations(work, mode, rows[:1]))
	must(t, m.SetStations(work, mode, rows))
	stale(old)
	for _, alias := range []string{"qa-device-1", "qa-device-2"} {
		old = get()
		offer, err := m.IssueStationOffer(work, []byte(`{"host":"station.example","slot":2,"stationDays":0}`), now)
		must(t, err)
		result, err := m.RegisterStation(work, stationRegistrationInput(offer.PairID, alias), now)
		must(t, err)
		if !result.Paired || result.Slot != 2 {
			t.Fatal("fixture registration failed")
		}
		_, err = m.SetStationLink(work, 2, offer.PairID, true)
		must(t, err)
		stale(old)
	}
	old = get()
	tree, err := m.NativeStations(work)
	must(t, err)
	must(t, m.LoadNativeStations(work, tree))
	stale(old)
}

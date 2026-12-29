package workspace

import (
	"reflect"
	"testing"
)

func TestStationModeRetainsInventoryAndSelection(t *testing.T) {
	m := New()
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Create(CreateRequest{Role: Comm, Target: w.ID, Contact: "测试"})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Start(w.ID); err != nil {
		t.Fatal(err)
	}
	list := []Station{{Slot: 1, Label: "首站", Online: true, Paused: true}, {Slot: 2, Online: true, Jobs: []string{"running"}}, {Slot: 3, Expired: true}}
	if m.SetStations(w.ID, "single", list) != nil || m.UseStation(w.ID, 2) != nil {
		t.Fatal("setup")
	}
	if m.SetStationMode("absent", "multi") != ErrNotFound || m.SetStationMode(c.ID, "multi") != ErrDenied || m.SetStationMode(w.ID, "") != ErrInvalid {
		t.Fatal("invalid mode accepted")
	}
	if err = m.SetStationMode(w.ID, "multi"); err != nil {
		t.Fatal(err)
	}
	for _, v := range list {
		got, err := m.SelectStation(w.ID, v.Slot)
		if err != nil || !reflect.DeepEqual(got, v) {
			t.Fatal(got, err)
		}
	}
	if err = m.SetStationMode(w.ID, "single"); err != nil {
		t.Fatal(err)
	}
	if _, err = m.SelectStation(w.ID, 1); err != ErrStation {
		t.Fatal("single picked another slot", err)
	}
	if err = m.UseStation(w.ID, 1); err != ErrState {
		t.Fatal("lost pending job", err)
	}
	if s, e := m.SelectStation(w.ID, 0); e != nil || s.Slot != 2 {
		t.Fatal(s, e)
	}
}

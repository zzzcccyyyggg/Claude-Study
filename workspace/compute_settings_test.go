package workspace

import (
	"slices"
	"testing"
	"time"
)

func TestComputePolicyRequests(t *testing.T) {
	for _, s := range []string{`null`, `{}`, `{"tiers":null}`, `{"tiers":["task","task"]}`, `{"tiers":["unknown"]}`, `{"tiers":[null]}`, `{"tiers":[],"slot":1}`} {
		if _, err := ParseComputeTiers([]byte(s)); err == nil {
			t.Fatal(s)
		}
	}
	tiers, e := ParseComputeTiers([]byte(`{"tiers":["native","task","script"]}`))
	if e != nil || !slices.Equal(tiers, []string{"task", "script", "native"}) {
		t.Fatal(tiers, e)
	}
	for _, s := range []string{`{"slot":1,"days":-1}`, `{"slot":1,"days":3651}`, `{"slot":0,"days":1}`, `{"slot":4,"days":0}`, `{"slot":1}`, `{"days":0}`} {
		if _, _, e := ParseRenewal([]byte(s)); e == nil {
			t.Fatal(s)
		}
	}
	for _, s := range []string{`{"slot":1,"days":0}`, `{"slot":3,"days":3650}`} {
		if _, _, e := ParseRenewal([]byte(s)); e != nil {
			t.Fatal(s)
		}
	}
	for _, s := range []string{`{"slot":0}`, `{"slot":null}`, `{"slot":1,"slot":2}`, `{"slot":4}`, `{"slot":"1"}`} {
		if _, e := ParseStationRemoval([]byte(s)); e == nil {
			t.Fatal(s)
		}
	}
}

func TestExpiryAndRemovalPreserveLabels(t *testing.T) {
	m := New()
	w, e := m.Create(CreateRequest{})
	if e != nil {
		t.Fatal(e)
	}
	rows := []Station{{Slot: 1, Label: "电脑", Online: true}, {Slot: 3, Online: true}}
	if e = m.SetStations(w.ID, "multi", rows); e != nil {
		t.Fatal(e)
	}
	start := time.Date(2024, 2, 28, 17, 0, 0, 0, time.UTC)
	result, e := m.RenewStation(w.ID, []byte(`{"slot":1,"days":1}`), start)
	if e != nil || *result.Expires != "2024-02-29T17:00:00Z" {
		t.Fatal(result, e)
	}
	for _, tc := range []struct {
		elapsed time.Duration
		expired bool
	}{{24*time.Hour - time.Nanosecond, false}, {24 * time.Hour, true}} {
		m.ExpireStations(start.Add(tc.elapsed))
		s, e := m.ComputeStatus(w.ID)
		if e != nil || s.Stations[0].Expired != tc.expired || len(s.Effective) == 0 != tc.expired || s.Stations[2].Expired {
			t.Fatal(s, e)
		}
	}
	if _, e = m.DisconnectStation(w.ID, []byte(`{"slot":1}`)); e != nil {
		t.Fatal(e)
	}
	s, _ := m.ComputeStatus(w.ID)
	if s.Paired || s.Stations[0].Label != "电脑" || s.Stations[0].Expires != nil || !s.Stations[2].Paired {
		t.Fatal(s)
	}
	if _, e = m.RenewStation(w.ID, []byte(`{"slot":1,"days":0}`), start); e == nil {
		t.Fatal("renewed missing slot")
	}
	if _, e = m.DisconnectStation(w.ID, nil); e != nil {
		t.Fatal(e)
	}
	s, _ = m.ComputeStatus(w.ID)
	if len(s.Set) != 0 || s.Stations[2].Paired {
		t.Fatal(s)
	}
	for _, viaRemove := range []bool{true, false} {
		if !viaRemove {
			if _, e = m.SetComputeTiers(w.ID, []byte(`{"tiers":[]}`)); e != nil {
				t.Fatal(e)
			}
			must(t, m.SetStations(w.ID, "multi", nil))
		}
		must(t, m.SetStations(w.ID, "multi", rows))
		s, e = m.ComputeStatus(w.ID)
		if e != nil || !s.Paired || len(s.Set) != 0 || len(s.Effective) != 0 {
			t.Fatal("registration restored a revoked grant", viaRemove, s, e)
		}
		if _, e = m.SetComputeTiers(w.ID, []byte(`{"tiers":["task"]}`)); e != nil {
			t.Fatal(e)
		}
		s, e = m.ComputeStatus(w.ID)
		if e != nil || !slices.Equal(s.Effective, []string{"task"}) {
			t.Fatal("could not re-enable explicitly", s, e)
		}
	}
}

package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestStationPendingNativeValidation(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	other := create(t, m, CreateRequest{})
	now := time.Unix(1700000000, 0)
	_, e := m.IssueStationOffer(w.ID, []byte(`{"host":"station.example","slot":2}`), now)
	must(t, e)
	files, e := m.NativeStations(w.ID)
	must(t, e)
	original := files[stationsLocal]
	if e = m.LoadNativeStationsLegacy(w.ID, files); !errors.Is(e, ErrInvalid) {
		t.Fatal("v30 accepted pending sidecar", e)
	}
	if e = m.LoadNativeStations(other.ID, files); !errors.Is(e, ErrInvalid) {
		t.Fatal("accepted duplicate pending ID across workspaces", e)
	}
	for _, change := range [][2]string{
		{`"serial":1`, `"serial":0`}, {`"serial":1`, `"serial":9007199254740992`},
		{`"slot":2`, `"slot":4`}, {`"slot":2`, `"slot":2,"slot":2`},
		{`"slot":2`, `"slot":2,"host":"station.example"`},
		{`"slot":2`, `"slot":2,"waiting":true`}, {`"slot":2`, `"slot":2,"online":true`},
		{`"stationDays":0`, `"stationDays":3651`}, {`"stationDays":0`, `"stationDays":false`},
		{`0000000000000001`, `0000000000000002`}, {`0000000000000001`, `01`},
		{`2023-11-21T22:13:20Z`, `invalid`},
	} {
		files[stationsLocal] = bytes.Replace(original, []byte(change[0]), []byte(change[1]), 1)
		if bytes.Equal(files[stationsLocal], original) || m.LoadNativeStations(w.ID, files) != ErrInvalid {
			t.Fatal(change)
		}
		after, _ := m.NativeStations(w.ID)
		if !bytes.Equal(original, after[stationsLocal]) {
			t.Fatal("failed import changed active offer")
		}
	}
	files[stationsLocal] = original
	must(t, m.LoadNativeStations(w.ID, files))
	after, e := m.NativeStations(w.ID)
	if e != nil || !reflect.DeepEqual(files, after) {
		t.Fatal("unstable pending projection", e)
	}
}

func TestStationPendingValidation(t *testing.T) {
	valid := `{"host":"station.example"}`
	if _, err := parseStationOffer([]byte(`{"host":"a\n"}`)); err != nil {
		t.Fatal(err)
	}
	q, e := parseStationOffer([]byte(valid))
	if e != nil || q.slot != 1 || q.days != 7 || q.stationDays != 0 || q.label != nil {
		t.Fatal(q, e)
	}
	full := `{"host":"` + strings.Repeat("x", 253) + `","port":65535,"slot":3,"days":30,"stationDays":3650,"label":" 设计 机-2."}`
	full += strings.Repeat(" ", 4096-len(full))
	q, e = parseStationOffer([]byte(full))
	if e != nil || q.slot != 3 || q.days != 30 || q.stationDays != 3650 || q.label == nil || *q.label != "设计 机-2." {
		t.Fatal(q, e)
	}
	for _, bad := range []string{
		`{"host":"a\r\n"}`, `{"host":"a\n\n"}`, `{"host":"a\nb"}`,
		``, `{}`, `[]`, `null`, `{"host":true}`, `{"host":"-a"}`, `{"host":"a."}`,
		`{"host":"station.example/path"}`, `{"host":"a","host":"b"}`, `{"Host":"a"}`,
		`{"host":"` + strings.Repeat("a", 254) + `"}`, full + " ",
		`{"host":"a","label":null}`, `{"host":"a","label":"?"}`,
		`{"host":"a","label":"0123456789abcdef "}`, `{"host":"a","slot":0}`,
		`{"host":"a","slot":4}`, `{"host":"a","slot":1.0}`, `{"host":"a","slot":"1"}`,
		`{"host":"a","days":true}`, `{"host":"a","days":-1}`, `{"host":"a","days":31}`,
		`{"host":"a","port":0}`, `{"host":"a","port":65536}`, `{"host":"a","stationDays":-1}`,
		`{"host":"a","stationDays":3651}`, `{"host":"a","extra":1}`,
	} {
		if _, e = parseStationOffer([]byte(bad)); !errors.Is(e, ErrInvalid) {
			t.Fatalf("accepted invalid input: %.80s", bad)
		}
	}
}

func TestStationPendingIndependentExpiry(t *testing.T) {
	m := New()
	w, e := m.Create(CreateRequest{})
	must(t, e)
	must(t, m.SetStations(w.ID, "multi", []Station{{Slot: 1, Label: "一号", Online: true, Jobs: []string{"running"}}}))
	now := time.Date(2024, 2, 28, 18, 0, 0, 250, time.FixedZone("fixture", 8*3600))
	receipt, e := m.IssueStationOffer(w.ID, []byte(`{"host":"station.example","days":1,"stationDays":30,"label":" 机房一号 "}`), now)
	must(t, e)
	raw, _ := json.Marshal(receipt)
	if !receipt.Offline || receipt.Slot != 1 || receipt.User != w.ID+"c" || receipt.Expires != "2024-02-29T10:00:00Z" || len(receipt.PairID) != 16 || strings.Contains(string(raw), "station.example") || strings.Contains(string(raw), "pairFile") {
		t.Fatal(string(raw))
	}
	v, e := m.ComputeStatus(w.ID)
	must(t, e)
	if !v.Waiting || !v.Online || !v.Paired || v.Pending == nil || v.Pending.PairID != receipt.PairID || *v.Pending.StationDays != 30 || v.Stations[0].Label != "机房一号" || v.Stations[0].Expires != nil {
		t.Fatal(v)
	}
	*v.Pending.StationDays = 28
	_, rows, e := m.StationInventory(w.ID)
	if e != nil || len(rows) != 1 || rows[0].Label != "机房一号" || !reflect.DeepEqual(rows[0].Jobs, []string{"running"}) {
		t.Fatal(rows, e)
	}
	deadline := now.Truncate(time.Second).Add(24 * time.Hour)
	m.ExpireStations(deadline.Add(-time.Nanosecond))
	before, _ := m.ComputeStatus(w.ID)
	if !before.Waiting || *before.Pending.StationDays != 30 {
		t.Fatal(before)
	}
	if changes := m.ExpireStationSlots(deadline); len(changes) != 0 {
		t.Fatal("offer expiry disconnected a station", changes)
	}
	after, _ := m.ComputeStatus(w.ID)
	if after.Waiting || !after.Pending.Expired || !after.Online || after.Stations[0].Expired || len(after.Effective) == 0 {
		t.Fatal(after)
	}
	other, e := m.IssueStationOffer(w.ID, []byte(`{"host":"station.example","slot":3,"days":0}`), deadline)
	must(t, e)
	if other.Expires != "9999-12-31T23:59:59Z" || other.PairID == receipt.PairID {
		t.Fatal(other)
	}
	_, e = m.LoadHostProfile([]byte("COMPUTE=off\nCOMPUTE_STATIONS=1"))
	must(t, e)
	if _, e = m.IssueStationOffer(w.ID, []byte(`{"host":"station.example"}`), now); !errors.Is(e, ErrDenied) {
		t.Fatal(e)
	}
	if _, e = m.RevokeStationOffer(w.ID, []byte(`{"slot":4}`)); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	rev, e := m.RevokeStationOffer(w.ID, []byte(`{"slot":1}`))
	if e != nil || !rev.Revoked || !rev.Paired || rev.Slot != 1 {
		t.Fatal(rev, e)
	}
	after, _ = m.ComputeStatus(w.ID)
	if after.Pending != nil || len(after.Stations) != 2 || after.Stations[1].Slot != 3 || !after.Stations[1].Waiting {
		t.Fatal(after)
	}
	for _, want := range []bool{true, false} {
		rev, e = m.RevokeStationOffer(w.ID, nil)
		if e != nil || rev.Revoked != want || !rev.Paired || rev.Slot != 0 {
			t.Fatal(rev, e)
		}
	}
}

func TestStationPendingAtomicRegistrationAndRemoval(t *testing.T) {
	m := New()
	w, e := m.Create(CreateRequest{})
	must(t, e)
	now := time.Date(2024, 2, 28, 10, 0, 0, 0, time.UTC)
	_, e = m.IssueStationOffer(w.ID, []byte(`{"host":"station.example","slot":1,"days":0,"stationDays":2,"label":"甲"}`), now)
	must(t, e)
	_, e = m.IssueStationOffer(w.ID, []byte(`{"host":"station.example","slot":2,"days":1,"label":"乙"}`), now)
	must(t, e)
	now = now.Add(24 * time.Hour)
	rows := []Station{{Slot: 1, Online: true}, {Slot: 2}}
	if err := m.SetStationsAt(w.ID, "multi", rows, now); !errors.Is(err, ErrDenied) {
		t.Fatal("expired registration passed", err)
	}
	v, _ := m.ComputeStatus(w.ID)
	if v.Paired || v.Pending == nil || v.Stations[1].Pending == nil || v.Stations[0].Expires != nil {
		t.Fatal(v)
	}
	_, e = m.IssueStationOffer(w.ID, []byte(`{"host":"station.example","slot":2,"label":""}`), now)
	must(t, e)
	must(t, m.SetStationsAt(w.ID, "multi", rows[:1], now))
	v, _ = m.ComputeStatus(w.ID)
	if len(v.Set) != 0 || len(v.Effective) != 0 {
		t.Fatal("first pairing implicitly granted task execution", v)
	}
	// The first station has no grant until an explicit administrator
	// choice. Verify that retiring it does not revoke the shared grant
	// while a second station's pairing is pending.
	_, e = m.SetComputeTiers(w.ID, []byte(`{"tiers":["task"]}`))
	must(t, e)
	if !v.Paired || v.Pending != nil || *v.Stations[0].Expires != "2024-03-02T10:00:00Z" || v.Stations[1].Label != "" || !v.Stations[1].Waiting {
		t.Fatal(v)
	}
	removed, e := m.DisconnectStation(w.ID, []byte(`{"slot":1}`))
	if e != nil || removed.Slot != 1 || !removed.KeysRemoved || !removed.Disconnected {
		t.Fatal(removed, e)
	}
	v, _ = m.ComputeStatus(w.ID)
	if v.Paired || len(v.Set) == 0 || !v.Stations[1].Waiting || v.Stations[0].Label != "甲" {
		t.Fatal(v)
	}
	removed, e = m.DisconnectStation(w.ID, []byte(`{"slot":2}`))
	if e != nil || removed.Slot != 0 || !removed.KeysRemoved || removed.Disconnected {
		t.Fatal(removed, e)
	}
	v, _ = m.ComputeStatus(w.ID)
	if len(v.Set) != 0 || v.Stations[1].Waiting || v.Stations[1].Pending != nil {
		t.Fatal(v)
	}
}

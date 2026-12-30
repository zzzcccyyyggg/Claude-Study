package workspace

import (
	"errors"
	"maps"
	"testing"
	"time"
)

func TestStationPolicyDisabledBeforePatch(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	must(t, m.SetStations(id, "single", []Station{{Slot: 1, Label: "原名", Online: true}}))
	for _, profile := range []string{"COMPUTE=off", "", "COMPUTE=task\nCOMPUTE=off"} {
		_, err := m.LoadHostProfile([]byte(profile))
		must(t, err)
		for _, patch := range []string{`{"mode":"multi","labels":{"1":"新名","3":"预留"}}`, `{"labels":{}}`, `{"mode":[]}`} {
			if got, err := m.ConfigureStations(id, []byte(patch)); err != ErrDenied || got.ID != "" || got.Labels != nil {
				t.Fatal("disabled host accepted a patch or checked its syntax first", got, err)
			}
		}
		if _, err := m.ConfigureStations("missing", nil); err != ErrNotFound {
			t.Fatal("workspace lookup must precede the installation check", err)
		}
	}
	_, err := m.LoadHostProfile([]byte("COMPUTE=task"))
	must(t, err)
	checkStationPatch(t, m, id, `{"labels":{}}`, "single", map[int]string{1: "原名"})
}

func TestStationPolicyLabelDiagnostic(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	for _, patch := range []string{
		`{"labels":{"1":"_开头"}}`,
		`{"mode":"multi","labels":{"2":"合法","3":"a/b"}}`,
		`{"labels":{"3":"!","1":false}}`,
		`{"labels":{"2":"甲\n乙"}}`,
		`{"labels":{"2":"甲\u001c乙"}}`,
	} {
		raw := []byte(patch)
		err := StationPatchError(raw)
		var usage *UsageError
		if !errors.Is(err, ErrInvalid) || !errors.As(err, &usage) || usage.Code != 2 ||
			usage.Step != "参数校验" || usage.Message != "备注只能用中文、字母、数字、空格和 ._-" {
			t.Fatal(patch, err)
		}
		if _, err := m.ConfigureStations(id, raw); err != ErrInvalid {
			t.Fatal("manager error changed", err)
		}
		if _, err := m.ConfigureStationsLegacy(id, raw); err != ErrInvalid {
			t.Fatal("historical error changed", err)
		}
	}
	checkStationPatch(t, m, id, `{"labels":{}}`, "single", map[int]string{})
	for _, patch := range []string{
		`{"labels":{"2":"1234567890123456!"}}`, `{"labels":{"1":false,"3":"!"}}`,
		`{"labels":{"1":null}}`, `{"labels":{"1":"","1":"重复"}}`, `{"labels":{"01":"a"}}`,
		`{"labels":{"1":"a"},"mode":"invalid"}`, `{"labels":null}`, `{}`,
	} {
		if err := StationPatchError([]byte(patch)); err != ErrInvalid {
			t.Fatal(patch, err)
		}
	}
	if err := StationPatchError([]byte(`{"mode":null,"labels":{"1":" 机房 A-2.0_ ","2":" "}}`)); err != nil {
		t.Fatal(err)
	}
	const trimmed = `{"labels":{"1":"\u001c\u001d 机房 A \u001e\u001f","2":"\u001c\u001f","3":"\u001e123456789012345"}}`
	if err := StationPatchError([]byte(trimmed)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ConfigureStationsLegacy(id, []byte(trimmed)); err != ErrInvalid {
		t.Fatal("legacy replay must retain the narrower whitespace rules", err)
	}
	checkStationPatch(t, m, id, trimmed, "single", map[int]string{1: "机房 A", 2: "", 3: "123456789012345"})
	over := []byte(`{"labels":{"1":"\u001c1234567890123456"}}`)
	if _, err := m.ConfigureStations(id, over); err != ErrInvalid || StationPatchError(over) != ErrInvalid {
		t.Fatal("raw length limit must precede trimming", err)
	}
	checkStationPatch(t, m, id, `{"labels":{}}`, "single", map[int]string{1: "机房 A", 3: "123456789012345"})
}

func TestStationPolicyExpiryOnlySlot(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	must(t, m.SetStations(id, "single", []Station{{Slot: 2, Online: true}}))
	const view = `{"labels":{}}`
	checkStationPatch(t, m, id, view, "single", map[int]string{})
	start := time.Date(2024, time.February, 28, 12, 0, 0, 0, time.UTC)
	finite, err := m.RenewStation(id, []byte(`{"slot":2,"days":1}`), start)
	must(t, err)
	if finite.Expires == nil || *finite.Expires != "2024-02-29T12:00:00Z" {
		t.Fatal(finite)
	}
	blank := map[int]string{2: ""}
	checkStationPatch(t, m, id, view, "single", blank)
	checkStationPatch(t, m, id, `{"labels":{"2":"二号"}}`, "single", map[int]string{2: "二号"})
	checkStationPatch(t, m, id, `{"labels":{"2":" "}}`, "single", blank)
	checkStationPatch(t, m, id, `{"mode":"multi"}`, "multi", blank)
	for _, d := range []time.Duration{24*time.Hour - time.Second, 24 * time.Hour} {
		m.ExpireStations(start.Add(d))
		checkStationPatch(t, m, id, view, "multi", blank)
		s, err := m.ComputeStatus(id)
		must(t, err)
		row := s.Stations[1]
		if row.Label != "" || row.Expires == nil || *row.Expires != *finite.Expires || row.Expired != (d >= 24*time.Hour) {
			t.Fatal(row)
		}
	}
	long, err := m.RenewStation(id, []byte(`{"slot":2,"days":0}`), start.Add(25*time.Hour))
	must(t, err)
	if long.Expires != nil {
		t.Fatal(long)
	}
	checkStationPatch(t, m, id, view, "multi", map[int]string{})
}

func TestStationPolicyRemovalAndPairing(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	must(t, m.SetStations(id, "single", []Station{{Slot: 1, Label: "保留"}, {Slot: 2, Label: "临时"}}))
	_, err := m.RenewStation(id, []byte(`{"slot":2,"days":2}`), time.Unix(1700000000, 0))
	must(t, err)
	checkStationPatch(t, m, id, `{"labels":{"2":""}}`, "single", map[int]string{1: "保留", 2: ""})
	_, err = m.DisconnectStation(id, []byte(`{"slot":2}`))
	must(t, err)
	checkStationPatch(t, m, id, `{"mode":null}`, "single", map[int]string{1: "保留"})
	must(t, m.SetStations(id, "single", []Station{{Slot: 1}, {Slot: 2, Label: "新机"}}))
	checkStationPatch(t, m, id, `{"labels":{}}`, "single", map[int]string{1: "保留", 2: "新机"})
	s, err := m.ComputeStatus(id)
	must(t, err)
	if got := s.Stations[1]; !got.Paired || got.Expires != nil || got.Expired || got.Label != "新机" {
		t.Fatal(got)
	}
}

func TestStationPolicyLegacyReplay(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	must(t, m.SetStations(id, "single", []Station{{Slot: 1}}))
	start := time.Unix(1700000000, 0)
	_, err := m.RenewStation(id, []byte(`{"slot":1,"days":1}`), start)
	must(t, err)
	_, err = m.LoadHostProfile([]byte("COMPUTE=off"))
	must(t, err)
	if legacy, err := m.ConfigureStationsLegacy(id, []byte(`{"mode":"multi","labels":{"3":"旧备注"}}`)); err != nil ||
		legacy.Mode != "multi" || !maps.Equal(legacy.Labels, map[int]string{3: "旧备注"}) {
		t.Fatal(legacy, err)
	}
	if _, err := m.ConfigureStations(id, []byte(`{"mode":"single"}`)); err != ErrDenied {
		t.Fatal("legacy call changed current policy", err)
	}
	_, err = m.LoadHostProfile([]byte("COMPUTE=task"))
	must(t, err)
	labels := map[int]string{1: "", 3: "旧备注"}
	checkStationPatch(t, m, id, `{"labels":{}}`, "multi", labels)
	m.ExpireStations(start.Add(24 * time.Hour))
	if old, err := m.ConfigureStationsLegacy(id, []byte(`{"labels":{}}`)); err != nil || !maps.Equal(old.Labels, labels) {
		t.Fatal(old, err)
	}
}

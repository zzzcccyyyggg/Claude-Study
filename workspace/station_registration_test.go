package workspace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const fixtureNonce = "0123456789abcdef0123456789abcdef"

func stationRegistrationInput(pairID, alias string) []byte {
	return []byte(fmt.Sprintf(`{"v":1,"pairId":%q,"nonce":%q,"pub":%q}`, pairID, fixtureNonce, alias))
}

func TestStationRegistrationFingerprint(t *testing.T) {
	// Independently serialized with Python struct.pack(">I11sI32s", ...).
	for alias, want := range map[string]string{
		"qa-device-1": "SHA256:mmjCgoAJIJE5TOiW6J+AoDGPHaHdnQhmpx5b/5Kj17Y",
		"qa-device-2": "SHA256:7MVgXGmg1RwDOWdMWXnUdiMITfkPOuts25ePQbDKZIM",
		"qa-device-3": "SHA256:QP9UaTzaN7TjOE0WcOuzXhqU/UFU7Pfn21MPBwqMXpQ",
		"qa-offer":    "", "qa-invalid": "", "qa-device-4": "", "": "",
	} {
		if got := StationDeviceFingerprint(alias); got != want {
			t.Fatal(alias, got)
		}
	}
}

func TestStationRegistrationStrictInput(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	now := time.Unix(1700000000, 0)
	offer, e := m.IssueStationOffer(w.ID, []byte(`{"host":"station.example"}`), now)
	must(t, e)
	must(t, ValidateStationRegistration(nil))
	empty, e := m.RegisterStation(w.ID, nil, now)
	must(t, e)
	body, e := json.Marshal(empty)
	if e != nil || string(body) != `{"id":"ws01","handled":false}` || empty.Result != nil || empty.Slot != 0 {
		t.Fatal(string(body), e)
	}
	for _, alias := range []string{"qa-device-1", "qa-device-2", "qa-device-3", "qa-invalid", "qa-offer"} {
		must(t, ValidateStationRegistration(stationRegistrationInput(offer.PairID, alias)))
	}
	good := string(stationRegistrationInput(offer.PairID, "qa-device-1"))
	full := good + strings.Repeat(" ", 4096-len(good))
	must(t, ValidateStationRegistration([]byte(full)))
	bad := []string{" ", `{}`, `[]`, `null`, full + " ", good + "{}", good[:len(good)-1] + `,"slot":1}`, good[:len(good)-1] + `,"v":1}`}
	for _, repl := range [][2]string{
		{`"v":1`, `"v":1.0`}, {`"v":1`, `"v":true`}, {`"v":1`, `"v":2`}, {`"v":1,`, ""},
		{"pairId", "PairId"}, {offer.PairID, "a"}, {offer.PairID, offer.PairID + `\n`}, {offer.PairID, "0123456789ABCDEf"},
		{fixtureNonce, fixtureNonce[1:]}, {fixtureNonce, fixtureNonce + "0"}, {fixtureNonce, strings.ToUpper(fixtureNonce)},
		{`"pub":"qa-device-1"`, `"pub":null`}, {"qa-device-1", "qa-device-4"}, {"qa-device-1", "unknown"},
		{"qa-device-1", " qa-device-1"}, {"qa-device-1", `qa-device-1\n`}, {"qa-device-1", "QA-DEVICE-1"},
		{"qa-device-1", string([]byte{0xff})},
	} {
		bad = append(bad, strings.Replace(good, repl[0], repl[1], 1))
	}
	for i, raw := range bad {
		if ValidateStationRegistration([]byte(raw)) != ErrInvalid {
			t.Fatal("validation accepted case", i)
		}
		got, e := m.RegisterStation(w.ID, []byte(raw), now)
		if e != ErrInvalid || got != (StationRegistration{}) {
			t.Fatal("registration accepted case", i, got, e)
		}
	}
	v, e := m.ComputeStatus(w.ID)
	if e != nil || !v.Waiting || v.Paired || v.Pending.PairID != offer.PairID {
		t.Fatal("bad input changed pairing", v, e)
	}
}

func TestStationRegistrationDecisionOrder(t *testing.T) {
	m, w, c := makeDesktop(t)
	now := time.Unix(1700000000, 0)
	issue := func() StationOfferReceipt {
		req, e := m.IssueStationOffer(w, []byte(`{"host":"station.example","slot":3,"days":1}`), now)
		must(t, e)
		return req
	}
	reject := func(id, pairID, alias, code string, at time.Time) {
		t.Helper()
		before, e := m.NativeStations(w)
		must(t, e)
		got, e := m.RegisterStation(id, stationRegistrationInput(pairID, alias), at)
		must(t, e)
		expected := StationRegistration{ID: id, Handled: true, Code: code, Result: &StationRegistrationResult{V: 1, Nonce: fixtureNonce, Code: code}}
		if !reflect.DeepEqual(got, expected) {
			t.Fatal(got, got.Result, expected)
		}
		data, e := json.Marshal(got)
		if e != nil || !bytes.Contains(data, []byte(`"paired":false`)) || bytes.Contains(data, []byte("fingerprint")) || bytes.Contains(data, []byte("slot")) {
			t.Fatal(string(data), e)
		}
		after, e := m.NativeStations(w)
		if e != nil || !reflect.DeepEqual(before, after) {
			t.Fatal("failed registration modified state", e)
		}
	}
	old := issue()
	next := issue()
	deadline := now.Add(24 * time.Hour)
	reject(c, old.PairID, "qa-invalid", "unavailable", now)
	reject("ws08", old.PairID, "qa-invalid", "unavailable", now)
	reject(w, old.PairID, "qa-invalid", "used", deadline)
	_, e := m.LoadHostProfile([]byte("COMPUTE=off"))
	must(t, e)
	reject(w, old.PairID, "qa-invalid", "unavailable", deadline)
	_, e = m.LoadHostProfile([]byte("COMPUTE=task\nCOMPUTE_STATIONS=2"))
	must(t, e)
	reject(w, next.PairID, "qa-invalid", "unavailable", deadline)
	_, e = m.LoadHostProfile([]byte("COMPUTE=task\nCOMPUTE_STATIONS=3"))
	must(t, e)
	reject(w, next.PairID, "qa-invalid", "expired", deadline)
	reject(w, next.PairID, "qa-device-2", "expired", deadline)
	_, e = m.RevokeStationOffer(w, []byte(`{"slot":3}`))
	must(t, e)
	reject(w, next.PairID, "qa-device-2", "used", deadline)
	active := issue()
	reject(w, active.PairID, "qa-offer", "invalid", now)
	reject(w, active.PairID, "qa-invalid", "invalid", now)
	got, e := m.RegisterStation(w, stationRegistrationInput(active.PairID, "qa-device-2"), deadline.Add(-time.Nanosecond))
	if e != nil || !got.Paired || got.Slot != 3 {
		t.Fatal(got, e)
	}
	reject(w, active.PairID, "qa-device-2", "used", deadline)
}

func TestStationRegistrationReplaceAndRestore(t *testing.T) {
	m, w, c := makeDesktop(t)
	now := time.Date(2024, 2, 28, 18, 0, 0, 900, time.FixedZone("fixture", 8*3600))
	must(t, m.SetStations(w, "multi", []Station{{Slot: 1, Online: true, Jobs: []string{"queued"}}, {Slot: 2, Online: true, Jobs: []string{"running"}}}))
	must(t, m.UseStation(w, 2))
	for _, n := range []int{1, 2} {
		_, e := m.UpdateDesktop(w, n, "settings", []byte(fixtureSettings), now)
		must(t, e)
	}
	_, e := m.RenewStation(w, []byte(`{"slot":2,"days":10}`), now)
	must(t, e)
	_, e = m.IssueStationOffer(w, []byte(`{"host":"station.example","days":0,"label":"邻机"}`), now)
	must(t, e)
	offer, e := m.IssueStationOffer(w, []byte(`{"host":"station.example","slot":2,"stationDays":2,"label":"新机"}`), now)
	must(t, e)
	before, e := m.ComputeStatus(w)
	must(t, e)
	old, e := m.DesktopStation(w, 1)
	must(t, e)
	registered := now.Add(24 * time.Hour)
	got, e := m.RegisterStation(w, stationRegistrationInput(offer.PairID, "qa-device-3"), registered)
	must(t, e)
	fp := StationDeviceFingerprint("qa-device-3")
	want := StationRegistration{ID: w, Handled: true, Paired: true, Slot: 2, Fingerprint: fp, Result: &StationRegistrationResult{V: 1, Nonce: fixtureNonce, OK: true, Fingerprint: fp}}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got, got.Result)
	}
	data, e := json.Marshal(got)
	if e != nil || bytes.Contains(data, []byte("slot")) || bytes.Contains(data, []byte("code")) || bytes.Contains(data, []byte("qa-device")) || bytes.Contains(data, []byte(offer.PairID)) {
		t.Fatal(string(data), e)
	}
	after, e := m.ComputeStatus(w)
	must(t, e)
	r := after.Stations[1]
	if !reflect.DeepEqual(before.Stations[0], after.Stations[0]) || !reflect.DeepEqual(before.Set, after.Set) || after.Mode != "multi" || !r.Paired || r.Online || r.Waiting || r.Pending != nil || r.Paused || r.Label != "新机" || r.Expired || r.Expires == nil || *r.Expires != "2024-03-02T10:00:00Z" {
		t.Fatal(after)
	}
	selected, e := m.SelectStation(w, 0)
	if e != nil || selected.Slot != 2 || len(selected.Jobs) != 0 {
		t.Fatal(selected, e)
	}
	one, e := m.RouteStation(c, w, 1)
	if e != nil || len(one.Jobs) != 1 || one.Jobs[0] != "queued" {
		t.Fatal(one, e)
	}
	if _, e = m.RouteStation(c, w, 2); e != ErrStation {
		t.Fatal("new offline station accepted work", e)
	}
	for range 2 {
		fresh, e := m.DesktopStation(w, 2)
		if e != nil || fresh.Configured || fresh.Status.Online {
			t.Fatal(fresh, e)
		}
		neighbor, e := m.DesktopStation(w, 1)
		if e != nil || !reflect.DeepEqual(old, neighbor) {
			t.Fatal(neighbor, e)
		}
		files, e := m.NativeStations(w)
		must(t, e)
		for _, b := range files {
			if bytes.Contains(b, []byte(fp)) || bytes.Contains(b, []byte(fixtureNonce)) || bytes.Contains(b, []byte("qa-device")) {
				t.Fatal("receipt material entered ordinary host files")
			}
		}
		must(t, m.LoadNativeStations(w, files))
		status, e := m.ComputeStatus(w)
		if e != nil || !reflect.DeepEqual(after, status) {
			t.Fatal(status, e)
		}
	}
	m.ExpireStations(registered.Add(48 * time.Hour))
	expired, e := m.ComputeStatus(w)
	if e != nil || !expired.Stations[1].Expired || expired.Stations[0].Expired {
		t.Fatal(expired, e)
	}
	offer, e = m.IssueStationOffer(w, []byte(`{"host":"station.example","slot":2,"days":0}`), registered.Add(48*time.Hour))
	must(t, e)
	got, e = m.RegisterStation(w, stationRegistrationInput(offer.PairID, "qa-device-1"), registered.Add(49*time.Hour))
	must(t, e)
	after, e = m.ComputeStatus(w)
	if e != nil || !got.Paired || after.Stations[1].Expires != nil || after.Stations[1].Expired {
		t.Fatal(after, e)
	}
}

func TestStationRegistrationConsumeOnce(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	now := time.Unix(1700000000, 0)
	offer, e := m.IssueStationOffer(w.ID, []byte(`{"host":"station.example"}`), now)
	must(t, e)
	raw := stationRegistrationInput(offer.PairID, "qa-device-1")
	var wg sync.WaitGroup
	const submissions = 12
	results := make(chan StationRegistration, submissions)
	for range submissions {
		wg.Go(func() {
			r, e := m.RegisterStation(w.ID, raw, now)
			if e != nil {
				t.Error(e)
			}
			results <- r
		})
	}
	wg.Wait()
	close(results)
	success, used := 0, 0
	for r := range results {
		if r.Paired && r.Slot == 1 {
			success++
		} else if r.Code == "used" && r.Slot == 0 {
			used++
		}
	}
	if success != 1 || used != submissions-1 {
		t.Fatal(success, used)
	}
	s, e := m.ComputeStatus(w.ID)
	if e != nil || !s.Paired || s.Online || s.Waiting || len(s.Set) != 0 || s.Mode != "single" {
		t.Fatal(s, e)
	}
	must(t, m.SetStationsAt(w.ID, "single", []Station{{Slot: 1, Online: true}}, now))
	s, e = m.ComputeStatus(w.ID)
	if e != nil || len(s.Set) != 0 || len(s.Effective) != 0 {
		t.Fatal("registration granted a tier", s, e)
	}
}

func TestStationRegistrationGeneration(t *testing.T) {
	m, w, _ := makeDesktop(t)
	now := time.Unix(1700000000, 0)
	issue := func(slot int) string {
		t.Helper()
		offer, e := m.IssueStationOffer(w, []byte(fmt.Sprintf(`{"host":"station.example","slot":%d}`, slot)), now)
		must(t, e)
		return offer.PairID
	}
	register := func(id string) {
		t.Helper()
		r, e := m.RegisterStation(w, stationRegistrationInput(id, "qa-device-1"), now)
		if e != nil || !r.Paired || !m.RegisteredStation(w, r.Slot, id) {
			t.Fatal("failed to record registration", r, e)
		}
	}
	one := issue(1)
	if m.RegisteredStation(w, 1, one) || m.RegisteredStation(w, 2, "") {
		t.Fatal("inventory or pending record counted as a registration")
	}
	register(one)
	for _, slot := range []int{-1, 0, 2, 3, 4} {
		if m.RegisteredStation(w, slot, one) {
			t.Fatal("matched wrong slot", slot)
		}
	}
	old := issue(2)
	register(old)
	next := issue(2)
	if !m.RegisteredStation(w, 2, old) || m.RegisteredStation(w, 2, next) {
		t.Fatal("issuing the replacement changed current registration")
	}
	_, e := m.RevokeStationOffer(w, []byte(`{"slot":2}`))
	must(t, e)
	if !m.RegisteredStation(w, 2, old) {
		t.Fatal("revocation removed registered station")
	}
	next = issue(2)
	register(next)
	if m.RegisteredStation(w, 2, old) || !m.RegisteredStation(w, 1, one) {
		t.Fatal("replacement did not isolate generations")
	}
	_, rows, e := m.StationInventory(w)
	must(t, e)
	data, _ := json.Marshal(rows)
	if bytes.Contains(data, []byte("pairId")) || bytes.Contains(data, []byte(next)) {
		t.Fatal("generation leaked into public inventory")
	}
	rows[1].Online = true
	must(t, m.SetStations(w, "single", rows))
	if !m.RegisteredStation(w, 2, next) {
		t.Fatal("inventory refresh invalidated registration")
	}
	must(t, m.SetStations(w, "single", rows[:1]))
	must(t, m.SetStations(w, "single", rows))
	if m.RegisteredStation(w, 2, next) || !m.RegisteredStation(w, 1, one) {
		t.Fatal("reused slot inherited previous generation")
	}
	_, e = m.DisconnectStation(w, []byte(`{"slot":1}`))
	must(t, e)
	must(t, m.SetStations(w, "multi", rows))
	if m.RegisteredStation(w, 1, one) {
		t.Fatal("disconnected slot retained old identity")
	}
}

func TestStationRegistrationNativeGeneration(t *testing.T) {
	m, w, _ := makeDesktop(t)
	now := time.Unix(1700000000, 0)
	issue := func(slot int) string {
		t.Helper()
		offer, e := m.IssueStationOffer(w, []byte(fmt.Sprintf(`{"host":"station.example","slot":%d}`, slot)), now)
		must(t, e)
		return offer.PairID
	}
	one := issue(1)
	two := issue(2)
	for _, id := range []string{one, two} {
		report, e := m.RegisterStation(w, stationRegistrationInput(id, "qa-device-3"), now)
		if e != nil || !report.Paired {
			t.Fatal(report, e)
		}
	}
	pending := issue(1)
	files, e := m.NativeStations(w)
	must(t, e)
	input := files[stationsLocal]
	if !bytes.Contains(input, []byte(one)) || !bytes.Contains(input, []byte(two)) || !bytes.Contains(input, []byte(pending)) {
		t.Fatal(string(input))
	}
	if m.LoadNativeStationsV31(w, files) != ErrInvalid || m.LoadNativeStationsLegacy(w, files) != ErrInvalid {
		t.Fatal("legacy import accepted registrations")
	}
	other := create(t, m, CreateRequest{})
	for _, id := range []string{two, pending, "", "0000000000000000", "0000000000000004", "000000000000000A", "1", "-1"} {
		files[stationsLocal] = bytes.Replace(input, []byte(one), []byte(id), 1)
		if m.LoadNativeStations(w, files) != ErrInvalid || !m.RegisteredStation(w, 1, one) || !m.RegisteredStation(w, 2, two) {
			t.Fatal("bad generation replaced state", id)
		}
	}
	// A serial from another owner's state must not hide a duplicated
	// active generation, even when the counters differ.
	files[stationsLocal] = bytes.Replace(input, []byte(`"serial":3`), []byte(`"serial":4`), 1)
	if m.LoadNativeStations(other.ID, files) != ErrInvalid {
		t.Fatal("accepted another workspace's active IDs")
	}
	files[stationsLocal] = input
	m2 := New()
	w2 := create(t, m2, CreateRequest{})
	must(t, m2.LoadNativeStations(w2.ID, files))
	if !m2.RegisteredStation(w2.ID, 1, one) || !m2.RegisteredStation(w2.ID, 2, two) || m2.RegisteredStation(w2.ID, 1, pending) {
		t.Fatal("fresh import lost or confused registered IDs")
	}
	after, e := m2.NativeStations(w2.ID)
	if e != nil || !reflect.DeepEqual(files, after) {
		t.Fatal("fresh import changed registered projection", e)
	}
	report, e := m2.RegisterStation(w2.ID, stationRegistrationInput(pending, "qa-device-1"), now)
	if e != nil || !report.Paired || m2.RegisteredStation(w2.ID, 1, one) || !m2.RegisteredStation(w2.ID, 1, pending) {
		t.Fatal("pending replacement after import failed", e)
	}
}

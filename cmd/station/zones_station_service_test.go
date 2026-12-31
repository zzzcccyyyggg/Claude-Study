package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/workspace"
)

const serviceNonce = "00000000000000000000000000000001"

func servicePayload(pair, device string) string {
	return fmt.Sprintf(`{"v":1,"pairId":%q,"nonce":%q,"pub":%q}`, pair, serviceNonce, device)
}

func serviceReceipt(f *collectionFlow, id, pair, device, code string) workspace.StationRegistration {
	f.t.Helper()
	got := policyAdmin(f, "register-key", id, servicePayload(pair, device))
	r, ok := got["data"].(workspace.StationRegistration)
	if !ok || got["ok"] != true || r.ID != id || !r.Handled || r.Code != code || r.Paired != (code == "") ||
		r.Result == nil || r.Result.V != 1 || r.Result.Nonce != serviceNonce || r.Result.OK != r.Paired ||
		r.Result.Code != code || r.Result.Fingerprint != r.Fingerprint || (r.Slot > 0) != r.Paired {
		f.t.Fatal(got)
	}
	if raw := string(nativeJSON(r)); strings.Contains(raw, "slot") || strings.Contains(raw, device) ||
		r.Paired && r.Fingerprint != workspace.StationDeviceFingerprint(device) || !r.Paired && r.Fingerprint != "" {
		f.t.Fatal(raw)
	}
	return r
}

func TestStationServicePreflight(t *testing.T) {
	f := collectionStart(t, false)
	empty := policyAdmin(f, "register-key", "ws01", "")
	if empty["ok"] != true || string(nativeJSON(empty["data"])) != `{"id":"ws01","handled":false}` {
		t.Fatal(empty)
	}
	pair := issueFixture(f, `{"host":"station.example","slot":2}`).PairID
	n := len(f.z.history.Events)
	valid := servicePayload(pair, "qa-device-1")
	for _, raw := range []string{
		`{}`, `null`, `[]`, servicePayload(pair, "other-device"),
		strings.Replace(valid, `"v":1`, `"v":true`, 1),
		strings.Replace(valid, `"v":1`, `"v":1,"v":1`, 1),
		strings.Replace(valid, serviceNonce, "other", 1),
		strings.Replace(valid, "}", `,"extra":true}`, 1),
	} {
		if r := policyAdmin(f, "register-key", "ws01", raw); r["code"] != 2 || r["data"] != nil {
			t.Fatal(raw, r)
		}
		bad := zoneRecord{Revision: 32, Request: zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"compute", "register-key", "ws01"}, Payload: json.RawMessage(raw)}}}
		if !sensitiveRecord(bad) {
			t.Fatal("invalid registration may enter history")
		}
	}
	f.reject(zoneInput{Op: "advance", Seconds: 1, Admin: &adminInput{Argv: []string{"compute", "register-key", "ws01"}, Payload: json.RawMessage(valid)}})
	if f.z.history.full || len(f.z.history.Events) != n {
		t.Fatal("invalid request persisted")
	}
	for _, id := range []string{"ws02", "ws08"} {
		serviceReceipt(f, id, pair, "qa-device-1", "unavailable")
	}
	for _, device := range []string{"qa-invalid", "qa-offer"} {
		serviceReceipt(f, "ws01", pair, device, "invalid")
	}
	if r := serviceReceipt(f, "ws01", pair, "qa-device-1", ""); r.Slot != 2 {
		t.Fatal(r)
	}
	serviceReceipt(f, "ws01", pair, "qa-device-1", "used")
	f.restart()
	if two := telemetryAdmin(f, "").Stations[1]; !two.Paired || two.Online || two.Waiting {
		t.Fatal(two)
	}
}

func TestStationServiceLegacyHistory(t *testing.T) {
	f := collectionStart(t, false)
	offer := issueFixture(f, `{"host":"station.example","slot":3,"days":1,"stationDays":2,"label":"新电脑"}`)
	f.z.history.Events[0].Revision = 31
	f.restart()
	if r := serviceReceipt(f, "ws01", offer.PairID, "qa-device-3", ""); r.Slot != 3 {
		t.Fatal(r)
	}
	f.restart()
	for _, g := range []*collectionFlow{f, hostCycle(t, f, false), hostCycle(t, f, true)} {
		s := telemetryAdmin(g, "").Stations[2]
		if !s.Paired || s.Online || s.Pending != nil || s.Label != "新电脑" || s.Expires == nil || *s.Expires != "2023-11-16T22:13:20Z" {
			t.Fatal(s)
		}
	}
	h := *f.z.history
	h.Events = slices.Clone(h.Events)
	h.Events[1].Revision = 31
	if _, err := replayConnectionHistory(t, &h); err == nil {
		t.Fatal("v31 accepted register-key")
	}
	h.Events[1].Revision = 32
	a := *h.Events[1].Request.Admin
	h.Events[1].Request.Admin = &a
	a.Payload = json.RawMessage(servicePayload(offer.PairID, "not-an-alias"))
	if _, err := replayConnectionHistory(t, &h); err == nil {
		t.Fatal("invalid fixture replayed")
	}
}

func TestStationServiceExpired(t *testing.T) {
	f := collectionStart(t, false)
	pair := issueFixture(f, `{"host":"station.example","slot":2,"days":1}`).PairID
	f.send(zoneInput{Op: "advance", Mode: "offline", Days: 1}, "advanced")
	serviceReceipt(f, "ws01", pair, "qa-device-1", "expired")
	f.restart()
	v := telemetryAdmin(f, "").Stations[1]
	if !v.Online || v.Waiting || v.Pending == nil || !v.Pending.Expired || v.Pending.PairID != pair {
		t.Fatal(v)
	}
}

func TestStationServiceReplacement(t *testing.T) {
	f := deferredFlow(t)
	first := assistantFolderTurn(f, "codex", "first.txt", "one")
	other := assistantFolderTurn(f, "claude", "second.txt", "two")
	submit := func(turn row, slot, name string) string {
		return f.send(pcObservation(turn, "--站", slot, "run", "ZIP打包", nativeInput+name, "--bg"), "submitted")["job"].(string)
	}
	one, two := submit(first, "1", "first.txt"), submit(other, "2", "second.txt")
	a, b := f.z.slots[1], f.z.slots[2]
	pair := issueFixture(f, `{"host":"station.example","slot":2,"label":"替换机"}`).PairID
	old := issueFixture(f, `{"host":"station.example","slot":3}`).PairID
	telemetryAdmin(f, `{"maxStations":3,"windowsVersion":"0.41.0","slots":[{"slot":1,"body":{"online":true,"version":"0.38.0"}},{"slot":2,"body":{"online":true,"version":"0.40.0"}}]}`)
	before := f.z.stationSeen("ws01", 1)
	if a == nil || b == nil || before == nil || f.z.stationSeen("ws01", 2) == nil {
		t.Fatal("missing live fixtures")
	}
	serviceReceipt(f, "ws01", pair, "qa-offer", "invalid")
	if f.z.slots[1] != a || f.z.slots[2] != b || f.z.findStationJob(two) == nil {
		t.Fatal("failed registration stopped a job")
	}
	serviceReceipt(f, "ws01", pair, "qa-device-2", "")
	if f.z.slots[1] != a || f.z.slots[2] != nil || f.z.findStationJob(two) != nil || f.z.findStationJob(one) == nil ||
		!bytes.Equal(f.z.stationSeen("ws01", 1), before) || f.z.stationSeen("ws01", 2) != nil ||
		f.z.telemetry["ws01"].WindowsVersion != "0.41.0" || slices.ContainsFunc(f.z.jobOwners, func(o stationOwner) bool { return o.slot == 2 }) {
		t.Fatal("wrong slot retired")
	}
	f.reject(pcObservation(other, "wait", two))
	f.reject(zoneInput{Op: "cancel", ID: two})
	s := telemetryAdmin(f, "")
	if !s.Stations[0].Online || s.Stations[1].Online || !s.Stations[1].Paired || s.Stations[1].Version != "" ||
		s.Stations[1].LastOnline != "" || s.Stations[2].Pending == nil || s.Stations[2].Pending.PairID != old {
		t.Fatal(s)
	}
	f.send(registrationRows(workspace.Station{Slot: 1, Online: true}, workspace.Station{Slot: 2, Online: true}), "stations")
	f.reject(zoneInput{Op: "wait", ID: two})
	got := f.send(pcObservation(first, "wait", one), "completed")
	if got["slot"] != 1 || got["job"] != one {
		t.Fatal(got)
	}
	f.restart()
	f.reject(zoneInput{Op: "wait", ID: two})
	if f.z.hasPendingJob() || len(f.z.slots) != 0 {
		t.Fatal("replay reattached the old station")
	}
}

func TestStationServiceDeferred(t *testing.T) {
	f := deferredFlow(t)
	d := deferredZIP(f, "codex", "file.txt", "saved")
	pair := issueFixture(f, `{"host":"station.example","slot":2}`).PairID
	serviceReceipt(f, "ws01", pair, "qa-device-2", "")
	if f.z.turns[d.id].deferred != nil {
		t.Fatal("new station inherited pending get")
	}
	f.send(registrationRows(workspace.Station{Slot: 1, Online: true}, workspace.Station{Slot: 2, Online: true}), "stations")
	f.reject(d.get(""))
	f.restart()
	f.reject(d.get(""))
}

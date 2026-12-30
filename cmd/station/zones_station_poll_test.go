package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
	"time"
	"wscompute/workspace"
)

func pollCommand(payload string) zoneInput {
	return zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"fw-compat"}, Payload: json.RawMessage(payload)}}
}

func checkPoll(f *collectionFlow, payload string, changed bool) {
	f.t.Helper()
	n := len(f.z.history.Events)
	if changed {
		n++
	}
	before := f.z.manager.FWCompat()
	r := f.send(pollCommand(payload), "admin")
	if r["ok"] != true || !reflect.DeepEqual(r["data"], before) || len(f.z.history.Events) != n {
		f.t.Fatal(r, n, len(f.z.history.Events))
	}
}

func TestStationPollActualUpload(t *testing.T) {
	f := collectionStart(t, false)
	checkPoll(f, "", false)
	if len(f.z.slots) != 0 {
		t.Fatal("poll opened a worker")
	}
	file := labFile{Name: "summary.txt", Data: []byte("batch")}
	sent := assistantPutTurn(f, "codex", file)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	assistantPut(f, sent, 2, []string{"素材/工作/summary.txt"}, []int64{5}, nativeInput+file.Name, "素材/工作/")
	n := len(f.z.history.Events)
	v := telemetryAdmin(f, "")
	x := v.Stations[1].LastXfer
	if x == nil || x.Kind != "put" || x.Bytes != 5 || v.LastXfer != nil || f.z.stationSeen("ws01", 2) != nil || len(f.z.history.Events) != n {
		t.Fatal(v)
	}
	checkPoll(f, `{"computeSeen":[]}`, false)
	checkPoll(f, "", true)
	event := f.z.history.Events[n]
	if event.Revision != zoneRevision || bytes.Contains(event.Request.Admin.Payload, []byte("summary")) || event.Outcome != nil {
		t.Fatal("upload or job was retained")
	}
	seen := workspace.ReadTelemetrySeen(f.z.stationSeen("ws01", 2))
	if !reflect.DeepEqual(x, seen.LastXfer) || seen.LastOnline != f.z.now.UTC().Format(time.RFC3339) {
		t.Fatal(seen)
	}
	checkPoll(f, "", false)
	f.send(zoneInput{Op: "advance", Seconds: 30}, "flushed")
	checkPoll(f, "", false)
	f.send(zoneInput{Op: "advance", Seconds: 30}, "flushed")
	checkPoll(f, "", true)
	if now := workspace.ReadTelemetrySeen(f.z.stationSeen("ws01", 2)).LastOnline; now == seen.LastOnline {
		t.Fatal(now)
	}
	f.restart()
	if len(f.z.slots) != 0 || !reflect.DeepEqual(telemetryAdmin(f, "").Stations[1].LastXfer, x) {
		t.Fatal("reopened upload or lost history")
	}
	f.send(zoneInput{Op: "advance", Seconds: 61}, "flushed")
	checkPoll(f, "", false)
}

func TestStationPollSupersedesJob(t *testing.T) {
	f := collectionStart(t, false)
	telemetryAdmin(f, policyReading)
	file := labFile{Name: "changed.txt", Data: []byte("next transfer")}
	sent := assistantPutTurn(f, "codex", file)
	assistantPut(f, sent, 1, []string{"素材/changed.txt"}, []int64{int64(len(file.Data))}, nativeInput+file.Name, "素材/")
	checkPoll(f, "", true)
	f.restart()
	read := telemetryAdmin(f, "")
	if read.Version != "0.41.0" || read.LastXfer == nil || read.LastXfer.Kind != "put" || read.LastXfer.Bytes != int64(len(file.Data)) || len(f.z.slots) != 0 {
		t.Fatal(read)
	}
}

func TestStationPollSelectiveWrite(t *testing.T) {
	f := collectionStart(t, false)
	const item = `{"id":"ws01","slot":1,"body":{"online":true,"last_xfer":{"kind":"put","bytes":91,"ms":6,"at":"2023-11-14T22:13:00Z"}}}`
	const two = `{"id":"ws01","slot":2,"body":{"online":true}}`
	checkPoll(f, `{"computeSeen":[`+two+`,`+item+`,{"id":"ws02","slot":1,"body":{"online":true}}]}`, true)
	if len(f.z.slots) != 0 || f.z.stationSeen("ws02", 1) != nil {
		t.Fatal("observations created a route")
	}
	prev := f.z.stationSeen("ws01", 1)
	f.send(zoneInput{Op: "advance", Seconds: 61}, "flushed")
	checkPoll(f, `{"computeSeen":[{"id":"ws01","slot":1,"writeFailed":true,"body":{"online":true}},`+two+`]}`, true)
	if !bytes.Equal(prev, f.z.stationSeen("ws01", 1)) || workspace.ReadTelemetrySeen(f.z.stationSeen("ws01", 2)).LastOnline != "2023-11-14T22:14:21Z" {
		t.Fatal("partial write changed another slot")
	}
	checkPoll(f, `{"computeSeen":[{"id":"ws01","slot":1,"body":{"online":true,"last_xfer":{"kind":"other","bytes":42,"at":"discard-me"}}}]}`, true)
	if bytes.Contains(nativeJSON(f.z.history.Events), []byte("discard-me")) {
		t.Fatal("saved raw malformed reading")
	}
	f.restart()
	s := workspace.ReadTelemetrySeen(f.z.stationSeen("ws01", 1))
	if s.LastXfer == nil || s.LastXfer.Bytes != 91 || s.LastOnline != "2023-11-14T22:14:21Z" {
		t.Fatal(s)
	}
}

func TestStationPollInvalidAtomic(t *testing.T) {
	f := collectionStart(t, false)
	const good = `{"id":"ws01","slot":2,"body":{"online":true}}`
	n := len(f.z.history.Events)
	for _, bad := range []string{good, `{"id":"ws03","slot":0}`, `{"id":"ws01","slot":1,"body":{"online":true,"grant":true}}`, `{"id":"ws03","slot":3,"Slot":1}`} {
		r := f.send(pollCommand(`{"computeSeen":[`+good+`,`+bad+`]}`), "admin")
		if r["ok"] != false || r["code"] != 2 || f.z.stationSeen("ws01", 2) != nil || len(f.z.history.Events) != n {
			t.Fatal(r)
		}
	}
	invalid := f.send(pollCommand(`{"computeSeen":[`+good+`],"refresh":{"computeUnits":-2}}`), "admin")
	if invalid["ok"] != false || f.z.stationSeen("ws01", 2) != nil || n != len(f.z.history.Events) {
		t.Fatal(invalid)
	}
}

func TestStationPollRevision(t *testing.T) {
	f := collectionStart(t, false)
	checkPoll(f, `{"computeSeen":[{"id":"ws01","slot":2,"body":{"online":true}}]}`, true)
	f.restart()
	if f.z.legacyV20 || f.z.stationSeen("ws01", 2) == nil {
		t.Fatal("lost poll")
	}
	h := f.z.history
	for i := range h.Events {
		h.Events[i].Revision = 20
	}
	if _, err := replayConnectionHistory(t, h); err == nil {
		t.Fatal("version 20 accepted a station poll")
	}
}

package workspace

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"wscompute/gate"
	"wscompute/proto"
)

func TestTelemetryFrame(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	connected := false
	snap := gate.Snapshot{Since: now, RTT: 13 * time.Millisecond, Station: &proto.StationStatus{
		Version: "0.37.7", UpdateTarget: "windows-arm64", VMDesktopConnected: &connected,
		Workload: &proto.Workload{MaxJobs: 16, CPUPercent: 40, MemoryMB: 4096,
			Running: []proto.ActiveJob{{ID: strings.Repeat("a", 26), Task: "自检", State: "running"}}}}}
	msg, err := proto.NewMsg("reply", 1, snap.Status())
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err = proto.WriteMsg(&wire, msg); err != nil {
		t.Fatal(err)
	}
	for n := range wire.Len() {
		raw, k, e := DecodeTelemetryFrame(wire.Bytes()[:n])
		if raw != nil || k != 0 || e != nil {
			t.Fatal(n, k, e)
		}
	}
	body, n, e := DecodeTelemetryFrame(bytes.Repeat(wire.Bytes(), 2))
	view := readTelemetryBody(body)
	if n != wire.Len() || e != nil || !view.Online || view.Version != "0.37.7" || view.RTTms == nil || *view.RTTms != 13 ||
		view.Workload == nil || len(view.Workload.Running) != 1 || view.VMDesktopConnected == nil || *view.VMDesktopConnected {
		t.Fatal(n, e, view)
	}
	for _, bad := range [][]byte{make([]byte, 4), binary.BigEndian.AppendUint32(nil, proto.MaxFrame+1), {0, 0, 0, 1, 0xff}, {0, 0, 0, 2, '{', '}'}} {
		if _, n, e := DecodeTelemetryFrame(bad); e != proto.ErrProtocol || n != 0 {
			t.Fatal(n, e)
		}
	}
}

func TestTelemetryProjection(t *testing.T) {
	m := New()
	w, err := m.Create(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.SetStations(w.ID, "multi", []Station{{Slot: 1, Online: true}, {Slot: 2, Online: true}}); err != nil {
		t.Fatal(err)
	}
	before, _ := m.ComputeStatus(w.ID)
	plain, err := m.ComputeTelemetry(w.ID, time.Unix(0, 0), TelemetryFixture{})
	if err != nil || !reflect.DeepEqual(plain, before) {
		t.Fatal("empty observation changed base status", plain, err)
	}
	q, err := ParseTelemetryFixture([]byte(`{"maxStations":1,"windowsVersion":"0.40.0","slots":[
		{"slot":1,"body":{"online":true,"version":"0.37.8","vm_web_sharing":false,"rtt_ms":0,"queue":0,"since":"bad","last_xfer":{"kind":"put","bytes":true}},
		 "seen":{"lastOnline":"2025-01-01T00:00:00Z","lastXfer":{"kind":"put","bytes":3,"ms":5,"at":"2025-01-01T00:00:00Z"}}},
		{"slot":2,"unavailable":true,"seen":{"lastOnline":"2025-02-01T00:00:00Z"}},
		{"slot":3,"pending":{"expires":"2026-01-01T00:00:01Z","matched":true,"stationDays":0}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 999999999, time.UTC)
	got, err := m.ComputeTelemetry(w.ID, now, q)
	if err != nil || !got.Online || len(got.Stations) != 3 || got.VMWebSharing == nil || *got.VMWebSharing ||
		got.Queue == nil || *got.Queue != 0 || got.Since != "" || got.RTTms != nil || got.UpdateVersion != "0.40.0" ||
		got.LastOnline != "2026-01-01T00:00:00Z" || got.LastXfer == nil || got.LastXfer.Bytes != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	if got.Stations[1].Online || got.Stations[1].LastOnline != "2025-02-01T00:00:00Z" ||
		!got.Stations[2].Waiting || got.Stations[2].Paired || got.Waiting {
		t.Fatal(got.Stations)
	}
	next, err := m.ComputeTelemetry(w.ID, now.Add(time.Nanosecond), q)
	if err != nil || len(next.Stations) != 2 {
		t.Fatal(next, err)
	}
	after, _ := m.ComputeStatus(w.ID)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("observation mutated policy or inventory")
	}
}

func TestTelemetrySeen(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	seen := []byte(`{"lastOnline":"2026-01-01T00:00:00Z","lastXfer":{"kind":"get","bytes":1,"ms":5,"at":"2025-01-01T00:00:00Z"}}`)
	for _, tc := range []struct {
		seconds int
		write   bool
	}{{-1, true}, {0, false}, {59, false}, {60, true}} {
		v, write := NextTelemetrySeen(now.Add(time.Duration(tc.seconds)*time.Second), []byte(`{"online":true}`), seen)
		if v.LastXfer == nil || v.LastXfer.Bytes != 1 || write != tc.write {
			t.Fatal(tc, v, write)
		}
	}
	next, ok := NextTelemetrySeen(now, []byte(`{"online":true,"last_xfer":{"kind":"get","bytes":2,"ms":5,"at":"2025-01-01T00:00:00Z"}}`), seen)
	if !ok || next.LastXfer == nil || next.LastXfer.Bytes != 2 {
		t.Fatal(next, ok)
	}
}

func TestTelemetryInputLimits(t *testing.T) {
	for _, q := range []string{`{"maxStations":0}`, `{"maxStations":4}`, `{"slots":[{"slot":1},{"slot":1}]}`,
		`{"slots":[{"slot":0}]}`, `{"slots":[{"slot":1,"body":{},"unavailable":true}]}`,
		`{"slots":[{"slot":1,"body":{"effective":["other"]}}]}`, `{"slots":[{"slot":1,"pending":{"extra":true}}]}`,
		`{"slots":[],"slots":[]}`, `{"windowsVersion":"01.2.3"}`} {
		if _, err := ParseTelemetryFixture([]byte(q)); err != ErrInvalid {
			t.Fatal(q, err)
		}
	}
	q, err := ParseTelemetryFixture([]byte(`{"slots":[{"slot":1,"body":{"online":true,"reason":"hidden","last_xfer":{"ignored":"hidden"}}}]}`))
	raw, _ := json.Marshal(q)
	if err != nil || bytes.Contains(raw, []byte("hidden")) {
		t.Fatal("untrusted values retained")
	}
}

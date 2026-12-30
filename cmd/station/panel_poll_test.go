package main

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"
	"wscompute/workspace"
)

func activePollPanel(t *testing.T) (*collectionFlow, *localPanel) {
	t.Helper()
	f := collectionStart(t, false)
	file := labFile{Name: "period.txt", Data: []byte("pulse")}
	sent := assistantPutTurn(f, "codex", file)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	assistantPut(f, sent, 2, []string{"素材/工作/period.txt"}, []int64{5}, nativeInput+file.Name, "素材/工作/")
	return f, &localPanel{z: f.z}
}

func TestPanelReadingRealWorker(t *testing.T) {
	f, p := activePollPanel(t)
	z := f.z
	start := z.now
	now := start.Add(6 * time.Hour)
	before := nativeJSON(z.history.Events)
	p.pollStationAt(t.Context(), now)
	seen := workspace.ReadTelemetrySeen(z.stationSeen("ws01", 2))
	if seen.LastOnline != now.Format(time.RFC3339) || seen.LastXfer == nil || seen.LastXfer.Kind != "put" || seen.LastXfer.Bytes != 5 || z.stationSeen("ws01", 1) != nil {
		t.Fatal(seen)
	}
	if bytes.Contains(nativeJSON(z.history.StationPolls), []byte("period.txt")) {
		t.Fatal("recorded a temporary filename")
	}
	p.pollStationAt(t.Context(), now.Add(59*time.Second))
	if !reflect.DeepEqual(seen, workspace.ReadTelemetrySeen(z.stationSeen("ws01", 2))) {
		t.Fatal("wrote early")
	}
	p.pollStationAt(t.Context(), now.Add(time.Minute))
	if len(z.history.StationPolls) != 1 || z.history.StationPolls[0].Seen.LastOnline != now.Add(time.Minute).Format(time.RFC3339) || !bytes.Equal(before, nativeJSON(z.history.Events)) || !z.now.Equal(start) {
		t.Fatal("timer aged the bridge or appended an event")
	}
	used := z.history.used
	prior := z.stationSeen("ws01", 2)
	f.restart()
	if f.z.now != start || len(f.z.slots) != 0 || !bytes.Equal(prior, f.z.stationSeen("ws01", 2)) || used != f.z.history.used {
		t.Fatal("lost reading, reopened station or changed budget")
	}
	p.z = f.z
	p.pollStationAt(t.Context(), now.Add(4*time.Hour))
	if len(f.z.slots) != 0 || !bytes.Equal(prior, f.z.stationSeen("ws01", 2)) {
		t.Fatal("cold timer reused a previous observation")
	}
}

func TestPanelReadingReallocation(t *testing.T) {
	f, p := activePollPanel(t)
	now := f.z.now.Add(time.Minute)
	p.pollStationAt(t.Context(), now)
	f.send(registrationRows(workspace.Station{Slot: 1, Online: true}, workspace.Station{Slot: 2}), "stations")
	prior := f.z.stationSeen("ws01", 2)
	if len(prior) == 0 {
		t.Fatal("lost offline history")
	}
	f.restart()
	if !bytes.Equal(prior, f.z.stationSeen("ws01", 2)) {
		t.Fatal("time of observation was not replayed before offline event")
	}
	f.send(registrationRows(workspace.Station{Slot: 1, Online: true}), "stations")
	f.send(registrationRows(workspace.Station{Slot: 1, Online: true}, workspace.Station{Slot: 2, Online: true}), "stations")
	f.restart()
	if f.z.stationSeen("ws01", 2) != nil {
		t.Fatal("later occupant inherited a poll")
	}
}

type refusingPanelStorage struct {
	zoneStorage
	writes int
	fail   bool
}

func (s *refusingPanelStorage) Save(_ string, _ any) error {
	s.writes++
	if s.fail {
		return errors.New("fixture write failed")
	}
	return nil
}

func TestPanelReadingBestEffort(t *testing.T) {
	f, p := activePollPanel(t)
	z := f.z
	store := &refusingPanelStorage{fail: true}
	z.store = store
	defer func() { z.store = nil }()
	orig := nativeJSON(z.history)
	used := z.history.used
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p.pollStationAt(ctx, z.now)
	if store.writes != 0 {
		t.Fatal("cancelled timer wrote a reading")
	}
	p.pollStationAt(t.Context(), z.now)
	if store.writes != 1 || z.fenced || p.storeFailed || z.history.used != used || z.stationSeen("ws01", 2) != nil || !bytes.Equal(orig, nativeJSON(z.history)) {
		t.Fatal("failed observation committed")
	}
	store.fail = false
	p.pollStationAt(t.Context(), z.now.Add(time.Second))
	p.pollStationAt(t.Context(), z.now.Add(31*time.Second))
	if store.writes != 2 || z.stationSeen("ws01", 2) == nil {
		t.Fatal("retry or debounce failed")
	}
	z.history.used = historyLimit - 256
	p.pollStationAt(t.Context(), z.now.Add(61*time.Second))
	if store.writes != 2 || p.storeFailed || z.history.full {
		t.Fatal("monitor consumed recovery budget")
	}
}

func TestPanelReadingCoalescing(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	p := localPanel{z: f.z}
	input := []stationPoll{
		{ID: "ws01", Slot: 1, Body: &stationPollBody{Online: true}},
		{ID: "ws01", Slot: 2, Body: &stationPollBody{Online: true}},
		{ID: "ws01", Slot: 3, Body: &stationPollBody{Online: true}},
	}
	for i := 0; i < 600; i++ {
		input[0].WriteFailed = i%2 != 0
		p.recordPanelPoll(t.Context(), f.z.now.Add(time.Duration(i)*time.Minute), input)
	}
	if len(f.z.history.Events) != 1 || len(f.z.history.StationPolls) != 2 || f.z.history.used > 2048 || f.z.stationSeen("ws01", 3) != nil {
		t.Fatal("unbounded timer history or unknown station")
	}
	first := f.z.stationSeen("ws01", 1)
	second := f.z.stationSeen("ws01", 2)
	if bytes.Equal(first, second) {
		t.Fatal("failed slot refreshed")
	}
	f.restart()
	if !bytes.Equal(first, f.z.stationSeen("ws01", 1)) || !bytes.Equal(second, f.z.stationSeen("ws01", 2)) {
		t.Fatal("independent timestamps were lost")
	}
	p.z = f.z
	p.recordPanelPoll(t.Context(), f.z.now, input[1:2])
	if workspace.ReadTelemetrySeen(f.z.stationSeen("ws01", 2)).LastOnline != f.z.now.Format(time.RFC3339) {
		t.Fatal("clock rollback was ignored")
	}
}

func TestPanelReadingInvalidProjection(t *testing.T) {
	f, p := activePollPanel(t)
	p.pollStationAt(t.Context(), f.z.now)
	h := *f.z.history
	orig := h.StationPolls[0]
	for _, kind := range []string{"duplicate", "early", "late", "slot", "invalid-time", "workspace", "negative", "old"} {
		h.Events = slices.Clone(f.z.history.Events)
		h.StationPolls = []panelReading{orig}
		r := &h.StationPolls[0]
		switch kind {
		case "duplicate":
			h.StationPolls = append(h.StationPolls, orig)
		case "early":
			r.After = 0
		case "late":
			r.After++
		case "slot":
			r.Slot = 3
		case "invalid-time":
			r.Seen.LastOnline = "tomorrow"
		case "workspace":
			r.ID = "ws02"
		case "negative":
			x := *r.Seen.LastXfer
			x.Ms = -1
			r.Seen.LastXfer = &x
		case "old":
			for i := range h.Events {
				h.Events[i].Revision = 22
			}
		}
		wire, e := h.checkpoint()
		if e != nil {
			t.Fatal(e)
		}
		if restored, err := restoreZones(t.Context(), wire["snapshot"].([]byte)); err == nil {
			restored.close()
			t.Fatalf("accepted %s", kind)
		}
	}
}

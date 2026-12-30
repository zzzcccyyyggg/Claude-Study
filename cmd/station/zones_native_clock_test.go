package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"wscompute/orca"
	"wscompute/wxbridge"
)

func TestNativeClockMatchesQueue(t *testing.T) {
	targets := map[string]string{"codex": "ext-codex"}
	for _, ns := range []int64{701168700, 701168800, 701169100, 0, 1, 999999999} {
		var source, restored orca.ActivityLedger
		now := time.Unix(1798648505, ns)
		end := now.Add(4 * time.Second)
		source.Start("甲", "ext-codex", now)
		source.End("甲", "ext-codex", end)
		raw, err := source.ExportTurns("甲", targets)
		if err != nil {
			t.Fatal(err)
		}
		var turns []struct{ Start, End float64 }
		if err = json.Unmarshal(raw, &turns); err != nil || len(turns) != 1 {
			t.Fatal(string(raw), err)
		}
		for stamp, got := range map[time.Time]float64{now: turns[0].Start, end: turns[0].End} {
			queued := wxbridge.NativeStamp(stamp)
			if want, err := queued.Float64(); err != nil || got != want {
				t.Errorf("queue %s vs turn %.17g (%v)", queued, got, err)
			}
		}
		if err := restored.ImportTurns("甲", raw, targets, nil, end); err != nil {
			t.Fatal("restoring at the exact end of a turn", err)
		}
	}
}

func TestNativeClockReplaysBothHistories(t *testing.T) {
	now := time.Unix(1798648505, 701168800).UTC()
	for _, current := range []bool{false, true} {
		h := &zoneHistory{Version: 1, Epoch: now, QueueClock: current}
		cp, err := h.checkpoint()
		if err != nil {
			t.Fatal(err)
		}
		z, err := restoreZones(context.Background(), cp["snapshot"].([]byte))
		if err != nil {
			t.Fatal(err)
		}
		z.activity.Start("甲", "ext-codex", z.now)
		raw, err := z.activity.ExportTurns("甲", map[string]string{"codex": "ext-codex"})
		z.close()
		var rows []struct{ Start float64 }
		if err != nil || json.Unmarshal(raw, &rows) != nil || len(rows) != 1 {
			t.Fatal(string(raw), err)
		}
		expected := float64(now.UnixNano()) / 1e9
		if current {
			expected, err = wxbridge.NativeStamp(now).Float64()
		}
		if err != nil || rows[0].Start != expected {
			t.Fatal(current, rows, expected, err)
		}
	}
}

func TestNativeClockPlainDirectoryAtOldTick(t *testing.T) {
	now := time.Unix(1798648505, 701168800)
	targets := map[string]string{"codex": "ext-codex"}
	old := orca.LegacyActivityLedger()
	old.Start("甲", "ext-codex", now)
	raw, err := old.ExportTurns("甲", targets)
	if err != nil {
		t.Fatal(err)
	}
	for _, waiting := range [][]string{nil, {"ext-codex"}} {
		var current orca.ActivityLedger
		if current.ImportTurns("甲", raw, targets, waiting, now.Add(-time.Microsecond)) == nil {
			t.Fatal("future turn")
		}
		if err = current.ImportTurns("甲", raw, targets, waiting, now); err != nil {
			t.Fatal(err)
		}
		current.End("甲", "ext-codex", now)
		current.Start("甲", "ext-codex", now)
		current.Restart("甲", []string{"ext-codex"}, nil, now)
		if _, err = current.ExportTurns("甲", targets); err != nil {
			t.Fatal(err)
		}
	}
}

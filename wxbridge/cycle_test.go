package wxbridge

import (
	"testing"
	"time"
)

func runCycle(c *Cycle, t time.Time, q CycleInput, s CycleScreen) CycleStep {
	if !c.Begin(t, q).Done {
		c.Observe(s)
	}
	return c.Finish(t)
}

func TestCycleControlAndPrepare(t *testing.T) {
	var c Cycle
	now := time.Unix(1700000000, 0)
	failed := runCycle(&c, now, CycleInput{Window: "no-window", Waiting: true}, CycleScreen{})
	if failed.State != "no-window" || !failed.Prepared || failed.Writes != 1 || failed.Read || failed.HoldBefore {
		t.Fatal(failed)
	}
	if s := c.Begin(now.Add(9*time.Second), CycleInput{}); !s.Done || s.Prepared || s.WriteStatus || s.State != "no-window" {
		t.Fatal(s)
	}
	ready := runCycle(&c, now.Add(10*time.Second), CycleInput{Blocked: true}, CycleScreen{})
	if ready.State != "not-ready" || !ready.Read || !ready.Prepared || !ready.Drain || !ready.WriteStatus {
		t.Fatal(ready)
	}
	if s := runCycle(&c, now.Add(20*time.Second), CycleInput{Blocked: true, Manual: true}, CycleScreen{}); s.State != "paused" || s.Select || s.Drain || !s.FlushAfter || s.Prepared {
		t.Fatal(s)
	}
	for _, tc := range []struct {
		in     CycleInput
		exit   int
		result string
		writes int
	}{
		{CycleInput{Off: true, Yield: true, ConfigChanged: true}, 3, "off", 2},
		{CycleInput{Yield: true, ConfigChanged: true}, 5, "yield", 2},
		{CycleInput{Blocked: true, Restored: true, ConfigChanged: true}, 4, "reload", 1},
		{CycleInput{ConfigChanged: true}, 4, "reload", 1},
	} {
		copy := c
		s := copy.Begin(now.Add(30*time.Second), tc.in)
		if !s.Done || !s.ForceFlush || s.ExitCode != tc.exit || s.Result != tc.result || s.Writes != tc.writes || s.Drain || s.Prepared || s.ConfigCheck == tc.in.Blocked && s.ExitCode == 4 {
			t.Fatal(tc, s)
		}
		if copy.Finish(now.Add(time.Hour)) != s {
			t.Fatal("finalization repeated")
		}
	}
	c.Reset()
	if c.State() != "starting" || c.HasSnapshot() {
		t.Fatal("reset retained a snapshot")
	}
}

func TestCycleStableAndReadFirst(t *testing.T) {
	var c Cycle
	at := func(n int) time.Time { return time.Unix(1700000000+int64(n), 0) }
	first := runCycle(&c, at(0), CycleInput{Waiting: true}, CycleScreen{Moving: true})
	if first.Read || first.SettleMS != 500 || !first.HoldAfter || !first.Drain || !first.Housekeep || first.HoldBefore {
		t.Fatal(first)
	}
	s := runCycle(&c, at(1), CycleInput{Waiting: true, SnapshotError: true}, CycleScreen{})
	if !s.HoldBefore || s.HoldAfter || !s.Read || s.SeenAt != at(0) || !c.HasSnapshot() {
		t.Fatal(s)
	}
	if c.Unsettled(true, true, true) || c.Unsettled(false, true, false) || !c.Unsettled(true, true, false) {
		t.Fatal("wrong pre-flush decision")
	}
	if s := c.Begin(at(2), CycleInput{Moved: true}); s.Result != "hold" || s.Drain || s.FlushAfter {
		t.Fatal(s)
	}
	if s := c.Begin(at(4), CycleInput{Moved: true}); s.Result != "hold" {
		t.Fatal(s)
	}
	if s := c.Begin(at(6), CycleInput{}); s.Result != "hold" {
		t.Fatal(s)
	}
	if s := c.Begin(at(7), CycleInput{}); !s.Select || s.Done {
		t.Fatal(s)
	}
	c.Switched(at(7))
	if s := c.Finish(at(7)); s.FlushAfter || s.Drain || c.HasSnapshot() {
		t.Fatal(s)
	}
	if s := runCycle(&c, at(21), CycleInput{}, CycleScreen{Moving: true}); s.Select || s.Read {
		t.Fatal(s)
	}
	if s := runCycle(&c, at(22), CycleInput{}, CycleScreen{}); !s.Select || !s.Read || s.SeenAt != at(21) {
		t.Fatal(s)
	}
	for _, n := range []int{81, 82} {
		if s := runCycle(&c, at(n), CycleInput{}, CycleScreen{Idle: n == 81}); s.Stale || s.Read {
			t.Fatal(s)
		}
	}
	if s := runCycle(&c, at(83), CycleInput{}, CycleScreen{Idle: true}); !s.Stale || !s.Read {
		t.Fatal(s)
	}
	c.Refreshed(at(90))
	if s := runCycle(&c, at(149), CycleInput{}, CycleScreen{Idle: true}); s.Stale || s.Read {
		t.Fatal(s)
	}
	if s := runCycle(&c, at(150), CycleInput{}, CycleScreen{Idle: true}); !s.Stale || !s.Read {
		t.Fatal(s)
	}
}

func TestCycleUnknownAndErrors(t *testing.T) {
	var c Cycle
	now := time.Unix(1700000000, 0)
	bad := runCycle(&c, now, CycleInput{}, CycleScreen{Unknown: true})
	if bad.State != "wrong-chat" || bad.Read || bad.FlushAfter || bad.Writes != 2 {
		t.Fatal(bad)
	}
	now = now.Add(10 * time.Second)
	fixed := runCycle(&c, now, CycleInput{}, CycleScreen{Unknown: true, Corrected: true})
	if fixed.Read || !fixed.HoldAfter || !fixed.Housekeep || fixed.Result != "running" {
		t.Fatal(fixed)
	}
	for i, ms := range []int64{1000, 2000, 5000, 10000, 30000, 60000, 60000} {
		s := c.Failed(now)
		if s.Errors != i+1 || s.Result != "error" || !s.WriteStatus || s.WaitMS != ms || s.ForceFlush || c.HasSnapshot() {
			t.Fatal(s)
		}
		now = now.Add(time.Duration(ms) * time.Millisecond)
	}
	if s := runCycle(&c, now, CycleInput{}, CycleScreen{}); s.Errors != 0 || !s.Read || !s.Prepared || s.WriteStatus {
		t.Fatal(s)
	}
	for i := 1; i <= 30; i++ {
		s := c.Failed(now)
		if s.Errors != i || (s.ExitCode == 1) != (i == 30) {
			t.Fatal(s)
		}
		if i == 30 && (s.Result != "crashed" || s.WaitMS != 0 || !s.ForceFlush || s.Writes != 1) {
			t.Fatal(s)
		}
	}
}

package wxbridge

import (
	"testing"
	"time"
)

func TestWatchDesktopOwnership(t *testing.T) {
	now := time.Unix(0, 0)
	var w Watch
	if !w.Start(false) || w.Start(true) || w.Poll(now, true, true).Phase != "yield" || w.Running() {
		t.Fatal(w)
	}
	if step := w.Poll(now.Add(4999*time.Millisecond), false, false); step.WaitMS != 1 || step.Run {
		t.Fatal(step)
	}
	now = now.Add(5 * time.Second)
	if s := w.Poll(now, true, false); s.Phase != "disabled" || s.WaitMS != 5000 {
		t.Fatal(s)
	}
	now = now.Add(5 * time.Second)
	if s := w.Poll(now, false, false); !s.Launch || !s.Run || s.Generation != 1 || !w.Running() {
		t.Fatal(s)
	}
	if s := w.Complete(now, CycleStep{ExitCode: 3}, false, true); s.Phase != "off" || s.WaitMS != 5000 {
		t.Fatal(s)
	}
	now = now.Add(5 * time.Second)
	if s := w.Poll(now, true, true); s.Phase != "off" || s.Run {
		t.Fatal(s)
	}
	now = now.Add(5 * time.Second)
	if !w.Poll(now, false, false).Launch {
		t.Fatal(w)
	}
	if s := w.Exit(now, 3, false); s.WaitMS != 0 || !w.Poll(now, false, false).Launch {
		t.Fatal(s)
	}
	if s := w.Exit(now, 0, false); s.Phase != "restart" || s.WaitMS != 5000 || !w.Active() {
		t.Fatal(s)
	}
}

func TestWatchOnceCompletion(t *testing.T) {
	var w Watch
	now := time.Unix(0, 0)
	w.Start(true)
	if s := w.Poll(now, true, false); s.Phase != "stopped" || s.Code != 0 || w.Active() {
		t.Fatal(s)
	}
	for _, code := range []int{0, 1, 3, 4, YieldCode} {
		if !w.Start(true) || !w.Poll(now, false, false).Launch {
			t.Fatal(w)
		}
		s := w.Exit(now, code, false)
		if s.Phase != "stopped" || s.Code != code || w.Active() || w.Running() || w.Poll(now.Add(time.Hour), false, false).Run {
			t.Fatal(s)
		}
	}
}

func TestWatchCrashAndLateWake(t *testing.T) {
	var w Watch
	var c Cycle
	now := time.Unix(0, 0)
	w.Start(false)
	for i := 1; i <= 30; i++ {
		s := w.Poll(now, false, false)
		if !s.Run || s.Generation != 1 || s.Launch != (i == 1) {
			t.Fatal(i, s)
		}
		if s.Launch {
			c.Start(now)
		}
		c.Begin(now, CycleInput{})
		fault := c.Failed(now)
		next := w.Complete(now, fault, false, false)
		if i < 30 {
			if next.Phase != "backoff" || next.WaitMS != fault.WaitMS+1000 {
				t.Fatal(i, next)
			}
		} else if next.Phase != "restart" || next.WaitMS != 5000 {
			t.Fatal(next)
		}
		now = now.Add(time.Duration(next.WaitMS) * time.Millisecond)
		if early := w.Poll(now.Add(-1*time.Nanosecond), false, false); early.Run || early.WaitMS != 1 {
			t.Fatal(early)
		}
	}
	now = now.Add(time.Hour)
	if s := w.Poll(now, false, false); s.Generation != 2 || !s.Launch {
		t.Fatal(s)
	}
	if s := w.Complete(now, CycleStep{}, true, false); s.Phase != "idle" || s.WaitMS != 5000 {
		t.Fatal(s)
	}
}

func TestWatchGenerationGuardsLateWorker(t *testing.T) {
	var w Watch
	now := time.Unix(100, 0)
	if !w.Start(false) {
		t.Fatal("start")
	}
	first := w.Poll(now, false, false)
	if !first.Launch || first.Generation != 1 {
		t.Fatal(first)
	}
	if got := w.ExitFor(now, first.Generation, 1, false); got.Phase != "restart" {
		t.Fatal(got)
	}
	second := w.Poll(now.Add(5*time.Second), false, false)
	if !second.Launch || second.Generation != 2 {
		t.Fatal(second)
	}
	// A completion from generation 1 must not put generation 2 to sleep or
	// apply the old failure code to the currently live worker.
	late := w.CompleteFor(now.Add(5*time.Second), first.Generation,
		CycleStep{ExitCode: 7, Result: "error", WaitMS: 60000}, false, false)
	if !late.Ignored || late.Phase != "stale" || late.Generation != first.Generation {
		t.Fatal(late)
	}
	if got := w.Poll(now.Add(5*time.Second), false, false); !got.Run || got.Generation != second.Generation || got.Phase != "running" {
		t.Fatal(got)
	}
	// Exit has the same guard. The live generation remains untouched.
	late = w.ExitFor(now.Add(5*time.Second), first.Generation, 0, false)
	if !late.Ignored || late.Phase != "stale" {
		t.Fatal(late)
	}
	if !w.Running() {
		t.Fatal("late exit stopped current worker")
	}
}

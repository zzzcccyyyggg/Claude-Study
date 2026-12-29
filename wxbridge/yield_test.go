package wxbridge

import (
	"sync"
	"testing"
	"time"
)

func TestYieldTimeline(t *testing.T) {
	var l YieldLock
	now := time.Unix(1000, 0)
	for _, step := range []struct {
		seconds         int64
		op, owner       string
		running         bool
		phase           string
		blocked, failed bool
	}{
		{0, "status", "", false, "idle", false, false},
		{0, "hold", "A", true, "waiting", true, false},
		{1, "hold", "B", false, "waiting", true, true},
		{2, "release", "B", false, "waiting", true, true},
		{14, "poll", "A", true, "waiting", true, false},
		{15, "poll", "A", true, "stalled", true, false},
		{20, "poll", "A", true, "final-wait", true, false},
		{25, "poll", "A", true, "timeout", false, false},
		{26, "hold", "B", true, "waiting", true, false},
		{27, "poll", "B", false, "diag", true, false},
		{28, "release", "A", false, "diag", true, true},
		{29, "release", "B", false, "idle", false, false},
		{30, "hold", "A", false, "diag", true, false},
		{31, "abandon", "A", false, "idle", false, false},
		{32, "hold", "../A", false, "idle", false, true},
	} {
		s, err := l.Step(now.Add(time.Duration(step.seconds)*time.Second), YieldEvent{Op: step.op, Owner: step.owner, Running: step.running})
		if (err != nil) != step.failed || s.Phase != step.phase || s.Blocked != step.blocked || l.Blocked() != s.Blocked || (s.Code == 5) != (s.Phase == "diag") {
			t.Fatalf("%+v => %+v %v", step, s, err)
		}
	}
}

func TestYieldConcurrentHolders(t *testing.T) {
	var l YieldLock
	var group sync.WaitGroup
	now := time.Unix(1000, 0)
	for _, id := range []string{"A", "B", "C", "D"} {
		group.Go(func() {
			ts := int64(910)
			s, err := l.Step(now, YieldEvent{Op: "hold", Owner: id, UpdatedAt: &ts})
			if (err == nil) != (s.Owner == id) || !s.Busy || !s.Blocked {
				t.Errorf("%s %+v: %v", id, s, err)
			}
		})
	}
	group.Wait()
	for _, ts := range []int64{909, 910, 911} {
		for _, state := range []string{"ready", "diag"} {
			var lock YieldLock
			s, err := lock.Step(now, YieldEvent{Op: "hold", Owner: "x", UpdatedAt: &ts, State: state})
			if err != nil || s.Busy != (ts >= 910 && state != "diag") {
				t.Fatal(ts, state, s, err)
			}
		}
	}
}

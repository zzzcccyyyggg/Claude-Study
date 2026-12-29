package wxbridge

import (
	"testing"
	"time"
)

func TestXferSweepClock(t *testing.T) {
	stamp := time.Unix(1700000000, 0)
	for _, d := range []time.Duration{-time.Second, 0, time.Hour, 24*time.Hour - time.Nanosecond, 24 * time.Hour, 24*time.Hour + time.Nanosecond, 48 * time.Hour} {
		if StaleStage(stamp.Add(d), stamp) != (d > 24*time.Hour) {
			t.Fatal(d)
		}
	}
	if StaleStage(stamp, time.Time{}) {
		t.Fatal("unknown staging time was treated as expired")
	}
}

func TestXferSweepPendingBatch(t *testing.T) {
	b := &Bridge{routes: []*route{{}, {batch: &batch{staged: []bool{false, false}}}}}
	if b.HasStagedBatch() {
		t.Fatal("old unstaged input")
	}
	b.routes[1].batch.staged[1] = true
	if !b.HasStagedBatch() || !b.HasStagedBatch() {
		t.Fatal("read consumed pending upload")
	}
	b.routes[1].batch = nil
	if b.HasStagedBatch() {
		t.Fatal("batch not released")
	}
}

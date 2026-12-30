package orca

import (
	"bytes"
	"testing"
	"time"
)

func TestSnapshotKeepsOnlyIdentifiedStationJobs(t *testing.T) {
	clock := func() time.Time { return time.Unix(1700000000, 0) }
	b := NewWithClock(clock)
	first := submit(t, b, "first", "a")
	lost := submit(t, b, "lost", "b")
	job := submit(t, b, "job", "a")
	next := submit(t, b, "next", "a")
	retry := submit(t, b, "retry", "c")
	sent := submit(t, b, "sent", "d")
	if !b.Begin(first.ID) || b.Complete(first.ID, "done") != nil || job.Position != 2 {
		t.Fatal("expected a promoted queue head")
	}
	for _, r := range []Receipt{lost, job, retry, sent} {
		if !b.Begin(r.ID) {
			t.Fatal(r.ID)
		}
	}
	if b.Fail(retry.ID, "unreachable", "receipt") != nil || b.Confirm(sent.ID, "") != nil {
		t.Fatal("failed to prepare the other handoffs")
	}
	keep := b.Pending()[1]
	if keep.ID != job.ID || keep.Position != 1 {
		t.Fatal(keep)
	}
	raw, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	mismatch := keep
	mismatch.Session = lost.Session
	wrongText := keep
	wrongText.Text = "changed"
	for _, invalid := range [][]Receipt{{first}, {keep, keep}, {job}, {next}, {sent}, {retry}, {mismatch}, {wrongText}} {
		if got, err := RestoreWithPendingJobs(raw, clock, invalid); err != ErrSnapshot || got != nil {
			t.Fatal("accepted stale or misbound job", invalid, err)
		}
	}
	plain, err := RestoreWithClock(raw, clock)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := plain.PendingReply(job.ID); !ok || r.Kind != "error" {
		t.Fatal("ordinary restore must still mark the unproven submission uncertain")
	}
	s, err := RestoreWithPendingJobs(raw, clock, []Receipt{keep})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Receipt{job, retry, sent, next} {
		want, _ := b.Progress(r.ID)
		got, ok := s.Progress(r.ID)
		// JSON preserves the deadline but cannot retain a process-local
		// location pointer (especially time.Local on UTC hosts).
		got.Next, want.Next = got.Next.UTC(), want.Next.UTC()
		if !ok || got != want {
			t.Fatal("changed handoff", r.ID, got)
		}
	}
	if s.Begin(job.ID) || s.Ready(next.ID) {
		t.Fatal("retained station job lost its exclusive turn")
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	again, err := RestoreWithPendingJobs(snap, clock, []Receipt{keep})
	if err != nil {
		t.Fatal(err)
	}
	if second, err := again.Snapshot(); err != nil || !bytes.Equal(snap, second) {
		t.Fatal("second recovery changed the queue")
	}
	for _, item := range []Receipt{first, lost} {
		m, ok := again.Peek()
		if !ok || m.RequestID != item.ID || (m.Kind == "error") != (item == lost) || !again.Ack(m.ID) {
			t.Fatal("outbox order changed", m)
		}
	}
	if _, ok := again.Peek(); ok || again.Complete(job.ID, "result") != nil || !again.Ready(next.ID) {
		t.Fatal("expected a single explicit collection before the next request")
	}
}

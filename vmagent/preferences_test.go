package vmagent

import (
	"testing"
	"wscompute/station"
)

// Hold the file lane so the real workers cannot finish ahead of an owner
// change. This tests scheduler admission rather than just reported limits.
func TestPreferenceFixedJobsReschedule(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 4)
	f.lane <- struct{}{}
	defer func() { <-f.lane }()
	defer j.Close()
	j.SetLocalPolicy(1, true, false)
	q := station.TaskRequest{Task: "自检"}
	var rows []*taskRow
	for i := 0; i < 5; i++ {
		item, e := j.submit(q)
		if e != nil {
			t.Fatal(e)
		}
		rows = append(rows, item)
	}
	if n := len(j.List(true)); n != 1 {
		t.Fatal("max jobs", n)
	}
	j.SetLocalPolicy(3, true, false)
	if n := len(j.List(true)); n != 3 {
		t.Fatal("queue not rescheduled", n)
	}
	j.SetLocalPolicy(1, true, false)
	if n := len(j.List(true)); n != 3 {
		t.Fatal("lowered limit cancelled jobs", n)
	}
	j.SetLocalPolicy(4, false, false)
	if _, e := j.submit(q); e == nil || len(j.List(false)) != 0 {
		t.Fatal("disabled tier was still usable")
	}
	for _, item := range rows {
		if state := waitFixed(t, item).State; state != "cancelled" {
			t.Fatal("expected cancellation", state)
		}
	}
	j.SetLocalPolicy(4, true, false)
	if len(j.List(true)) != 0 || len(j.List(false)) != len(rows) {
		t.Fatal("old work resubmitted")
	}
	for _, item := range j.List(false) {
		if item.State != "cancelled" {
			t.Fatal(item)
		}
	}
}

package vmagent

import (
	"errors"
	"testing"

	"wscompute/station"
)

func TestGuestReservationRejectsRunningAndDuplicate(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 1)
	f.lane <- struct{}{}
	defer func() { <-f.lane }()
	defer j.Close()
	reject := func(mb int, code string) {
		t.Helper()
		var pe *station.PowerError
		if e := j.ReserveVM(mb); !errors.As(e, &pe) || pe.Code != code {
			t.Fatal("reservation should fail", mb, e)
		}
	}
	reject(0, "memory")
	reject(2049, "memory")
	row, e := j.submit(station.TaskRequest{Task: "自检"})
	if e != nil || len(j.List(true)) != 1 {
		t.Fatal("failed reservation changed scheduling", e)
	}
	reject(1536, "busy")
	if _, e := j.action(row.info.ID, true); e != nil || waitFixed(t, row).State != "cancelled" {
		t.Fatal("cannot cancel", e)
	}
	if err := j.ReserveVM(1536); err != nil {
		t.Fatal(err)
	}
	reject(1536, "busy")
	j.ReleaseVM()
	j.ReleaseVM()
	if err := j.ReserveVM(1536); err != nil {
		t.Fatal("release not idempotent", err)
	}
}

func TestGuestReservationDivisionAndDrain(t *testing.T) {
	f := newTestFolder(t, -1)
	j := NewFixedJobs(f, 4)
	f.lane <- struct{}{}
	defer func() { <-f.lane }()
	defer j.Close()
	limits := station.Settings{MaxJobs: 3, MemoryMB: 2045}
	j.SetLocalSettings(limits, true, false)
	if err := j.ReserveVM(1536); err != nil {
		t.Fatal(err)
	}
	var rows []*taskRow
	for range 5 {
		r, e := j.submit(station.TaskRequest{Task: "自检"})
		if e != nil {
			t.Fatal(e)
		}
		rows = append(rows, r)
	}
	if len(j.List(true)) != 0 || len(j.List(false)) != 5 {
		t.Fatal("509 MB must leave five queued rows", j.List(false))
	}
	limits.MemoryMB++
	if j.SetLocalSettings(limits, true, false) || len(j.List(true)) != 3 {
		t.Fatal("510/3 equals 512/3", j.List(false))
	}
	limits.MemoryMB = 1536
	if j.SetLocalSettings(limits, true, false) || len(j.List(true)) != 3 {
		t.Fatal("existing work must drain", j.List(false))
	}
	id := rows[0].info.ID
	if _, e := j.action(id, true); e != nil || waitFixed(t, rows[0]).State != "cancelled" || len(j.List(true)) != 2 {
		t.Fatal("a queued row started early", e, j.List(false))
	}
	limits.MemoryMB--
	if !j.SetLocalSettings(limits, true, false) || len(j.List(true)) != 2 {
		t.Fatal("overcommit must wait for actual stop", j.List(false))
	}
	j.ReleaseVM()
	if len(j.List(true)) != 3 {
		t.Fatal("release did not refill available slots", j.List(false))
	}
	for i, want := range []string{"cancelled", "running", "running", "running", "queued"} {
		if got, e := j.action(rows[i].info.ID, false); e != nil || got.State != want {
			t.Fatal(i, got.State, want, e)
		}
	}
}

func TestGuestReservationRevocationAndCancel(t *testing.T) {
	j := NewFixedJobs(newTestFolder(t, -1), 2)
	defer j.Close()
	limits := station.Settings{MaxJobs: 2, MemoryMB: 1536}
	j.SetLocalSettings(limits, true, true)
	if err := j.ReserveVM(1536); err != nil {
		t.Fatal(err)
	}
	a, err := j.submit(station.TaskRequest{Task: "自检"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := j.submit(station.TaskRequest{Task: "自检"})
	if err != nil {
		t.Fatal(err)
	}
	batch := &scriptBatch{max: 1}
	scripts, err := j.enqueue([]station.TaskRequest{{Task: "受控程序"}, {Task: "受控程序"}}, batch)
	if err != nil || len(j.List(true)) != 0 {
		t.Fatal("no job may start", err)
	}
	if _, err = j.action(a.info.ID, true); err != nil {
		t.Fatal(err)
	}
	j.SetLocalSettings(limits, true, false)
	j.SetLocalPolicy(4, true, true)
	if len(j.List(true)) != 0 {
		t.Fatal("grant bypassed reservation")
	}
	j.ReleaseVM()
	for _, r := range append(scripts, a) {
		if got := waitFixed(t, r); got.State != "cancelled" {
			t.Fatal("cancelled row ran again", got)
		}
	}
	if got := waitFixed(t, b); got.State != "done" {
		t.Fatal("lost queued row", got)
	}
}

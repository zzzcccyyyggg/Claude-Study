package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/workspace"
)

func slotTestWait(t *testing.T, ctx context.Context, s *localSlot, id string) labTask {
	t.Helper()
	for {
		v, err := s.wait(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if v.ID != id || len(v.Trace) == 0 || v.Trace[0] != "wait" {
			t.Fatal(v)
		}
		if !slotJobPending(v.State) {
			return v
		}
		if v.Text != "" || v.File != nil || len(v.Trace) != 1 {
			t.Fatal(v)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func TestSlotJobCollectAndForget(t *testing.T) {
	s, err := openLocalSlot()
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if rows, e := s.list(ctx); e != nil || rows == nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
	data := []byte("name,value\na,2\n")
	sum := digestFile(data)
	files := []labFile{{Name: "测试.csv", Data: data}}
	a, err := s.launch(ctx, "文件校验", files, strings.ToUpper(sum))
	if err != nil || a.ID == "" || a.Text != "" || a.File != nil || !slices.Equal(a.Trace, []string{"put", "run"}) {
		t.Fatal(a, err)
	}
	b, err := s.launch(ctx, "ZIP打包", files)
	if err != nil || b.ID == a.ID || b.Text != "" || b.File != nil || !slices.Equal(b.Trace, []string{"put", "run"}) {
		t.Fatal(b, err)
	}
	clear(data) // A later mutation cannot change the submitted digest.
	files[0].Name = "另一个名字.csv"
	result := slotTestWait(t, ctx, s, a.ID)
	if result.State != "done" || !strings.Contains(result.Text, "测试.csv") || !strings.Contains(result.Text, sum) || len(result.Trace) != 1 {
		t.Fatal(result)
	}
	archive := slotTestWait(t, ctx, s, b.ID)
	if archive.State != "done" || archive.File == nil || len(archive.File.Data) == 0 || !slices.Equal(archive.Trace, []string{"wait", "get"}) {
		t.Fatal(archive)
	}
	if v, e := s.cancel(ctx, b.ID); e != nil || v.State != "done" || v.File != nil || !slices.Equal(v.Trace, []string{"cancel"}) {
		t.Fatal(v, e)
	}
	again := slotTestWait(t, ctx, s, b.ID)
	if !bytes.Equal(again.File.Data, archive.File.Data) {
		t.Fatal("repeated result changed")
	}
	if rows, e := s.list(ctx); e != nil || len(rows) != 2 || rows[0].ID != b.ID || rows[1].ID != a.ID || rows[0].State != "done" || rows[1].State != "done" {
		t.Fatal(rows, e)
	}
	s.forget(a.ID)
	before := s.seq
	if _, e := s.wait(ctx, a.ID); e == nil || s.seq != before {
		t.Fatal(e)
	}
	if _, e := s.cancel(ctx, a.ID); e == nil || s.seq != before {
		t.Fatal(e)
	}
	if rows, e := s.list(ctx); e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	if _, e := s.wait(ctx, a.ID); e == nil {
		t.Fatal("list restored a forgotten reference")
	}
	s.forget(b.ID)
	if len(s.checks) != 0 {
		t.Fatal("checks retained")
	}
}

func TestSlotJobIsolationAndFailure(t *testing.T) {
	a, e := openLocalSlot()
	if e != nil {
		t.Fatal(e)
	}
	defer a.close()
	b, e := openLocalSlot()
	if e != nil {
		t.Fatal(e)
	}
	defer b.close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, e := a.launch(ctx, "文件校验", []labFile{{Name: "a.txt", Data: []byte("abcd")}}, strings.Repeat("0", 64))
	if e != nil {
		t.Fatal(e)
	}
	if _, err := b.wait(ctx, req.ID); err == nil {
		t.Fatal("cross-slot result")
	}
	if _, err := b.cancel(ctx, req.ID); err == nil || b.seq != 0 {
		t.Fatal("cross-slot cancellation")
	}
	bad := slotTestWait(t, ctx, a, req.ID)
	if bad.State != "failed" || bad.Text != "" || bad.File != nil {
		t.Fatal(bad)
	}
	if v, e := a.cancel(ctx, req.ID); e != nil || v.State != "failed" {
		t.Fatal(v, e)
	}
	if rows, e := a.list(ctx); e != nil || len(rows) != 1 || rows[0].State != "failed" {
		t.Fatal(rows, e)
	}
	before := a.seq
	for _, kind := range []string{"exec", "script", "受控程序"} {
		if _, e := a.launch(ctx, kind, nil); e == nil || a.seq != before {
			t.Fatal(kind, e)
		}
	}
	a.gateway.State.Policy.Set = nil
	if _, e := a.wait(ctx, req.ID); e == nil {
		t.Fatal("revoked wait")
	}
	a.gateway.State.Policy.Set = []string{"task"}
	a.forget(req.ID)
	if v, e := a.run(ctx, "自检", nil); e != nil || v.State != "done" || len(a.checks) != 0 {
		t.Fatal(v, e)
	}
}

// Pause the file lane at its cancellation check before a no-op request.
// This holds work queued deterministically without adding a delay task or
// changing how real VM jobs are started, cancelled and published.
type slotLaneBarrier struct {
	context.Context
	entered chan struct{}
	resume  chan struct{}
}

func (b *slotLaneBarrier) Err() error {
	select {
	case <-b.entered:
	default:
		close(b.entered)
	}
	<-b.resume
	return b.Context.Err()
}

func blockedJobSlot(t *testing.T) *localSlot {
	t.Helper()
	d, err := vmagent.OpenDiskProjects(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	area, err := vmagent.OpenFileArea(d, 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { area.Close() })
	folder, err := vmagent.OpenFolderService(area)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { folder.Close() })
	s := &localSlot{done: make(chan error, 1), cleanup: func() {}}
	s.gateway.State = gate.Snapshot{Paired: true, Policy: gate.PolicyFile{Server: []string{"task"}, Set: []string{"task"}}}
	a, b := net.Pipe()
	go func() { defer b.Close(); s.done <- serveObserved(b, folder, nil, nil) }()
	if err = s.gateway.AttachLocal(a); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	barrier := &slotLaneBarrier{t.Context(), make(chan struct{}), make(chan struct{})}
	done := make(chan struct{})
	// ID zero is reserved for the internal fixture.folder lane. Use a valid
	// release frame here so the barrier exercises lane ownership without
	// bypassing the station request-ID boundary.
	release, err := proto.NewMsg("fixture.folder", 0, station.FileSlice{Op: "release", Xfer: strings.Repeat("0", 32)})
	if err != nil {
		t.Fatal(err)
	}
	go func() { defer close(done); _, _ = folder.Handle(barrier, release) }()
	t.Cleanup(func() { close(barrier.resume); <-done })
	select {
	case <-barrier.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("file lane never reserved")
	}
	return s
}

func TestSlotJobActiveCancellation(t *testing.T) {
	s := blockedJobSlot(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var ids []string
	for i := range 5 {
		req, e := s.launch(ctx, "自检", nil)
		if e != nil || i < 4 && req.State != "running" || i == 4 && req.State != "queued" || !slices.Equal(req.Trace, []string{"run"}) {
			t.Fatal(req, e)
		}
		ids = append(ids, req.ID)
	}
	if r, e := s.wait(ctx, ids[4]); e != nil || r.State != "queued" || r.Text != "" {
		t.Fatal(r, e)
	}
	if v, e := s.cancel(ctx, ids[4]); e != nil || v.State != "cancelled" {
		t.Fatal(v, e)
	}
	for _, id := range ids[:4] {
		if v, e := s.cancel(ctx, id); e != nil || v.State != "cancelling" {
			t.Fatal(v, e)
		}
	}
	for _, id := range ids {
		v := slotTestWait(t, ctx, s, id)
		if v.State != "cancelled" || v.Text != "" || v.File != nil {
			t.Fatal(v)
		}
		s.forget(id)
	}
	rows, e := s.list(ctx)
	if e != nil || len(rows) != 5 {
		t.Fatal(rows, e)
	}
	for i, row := range rows {
		if row.ID != ids[4-i] || row.State != "cancelled" {
			t.Fatal(rows)
		}
	}
	short, stop := context.WithTimeout(ctx, 80*time.Millisecond)
	defer stop()
	v, e := s.run(short, "自检", nil)
	if !errors.Is(e, context.DeadlineExceeded) || len(v.Trace) < 2 || v.Trace[0] != "run" || v.Trace[len(v.Trace)-1] != "cancel" || len(s.checks) != 0 {
		t.Fatal(v, e)
	}
}

func TestSlotJobRejectsWrongResult(t *testing.T) {
	s := &localSlot{}
	for _, id := range []string{"", "vm-native", "bad\n", "任务", strings.Repeat("a", 65)} {
		if validSlotJob(id, "自检", "done") {
			t.Fatal(id)
		}
	}
	ref := slotJobCheck{task: "ZIP打包"}
	task := labTask{ID: "first", Task: ref.task, State: "done"}
	for _, name := range []string{"成果/packed-second.zip", "成果/../成果/packed-first.zip", "成果/packed-first.zip.exe", "素材/packed-first.zip"} {
		job := station.JobInfo{ID: task.ID, Task: task.Task, State: "done"}
		job.Output = &station.OutputFile{Path: name, Bytes: 3}
		if _, e := s.collectFixed(t.Context(), task, job, ref); e == nil || s.seq != 0 {
			t.Fatal(name, e)
		}
	}
}

// Use the same real local worker for both scheduling and the selection check.
// The synthetic workstation inventory itself reports no outstanding jobs.
func TestSlotJobBusyStationCannotSwitch(t *testing.T) {
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	defer z.close()
	s := blockedJobSlot(t)
	z.slots[1] = s
	defer delete(z.slots, 1) // blockedJobSlot owns cleanup
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var ids []string
	for i := range 5 {
		v, e := s.launch(ctx, "自检", nil)
		if e != nil || i < 4 && v.State != "running" || i == 4 && v.State != "queued" {
			t.Fatal(i, v, e)
		}
		ids = append(ids, v.ID)
	}
	if e := z.selectStation(ctx, 1); e != nil {
		t.Fatal("selecting the current station must be harmless", e)
	}
	blocked := func() {
		t.Helper()
		if _, e := z.event(ctx, zoneInput{Op: "select", Slot: 2}); !errors.Is(e, workspace.ErrState) {
			t.Fatal("busy station switch", e)
		}
		if active, e := z.manager.SelectStation(z.work, 0); e != nil || active.Slot != 1 {
			t.Fatal(active, e)
		}
	}
	blocked()
	// Cancel the queued job first. A single remaining worker still blocks.
	for i := len(ids) - 1; i >= 0; i-- {
		if _, e := s.cancel(ctx, ids[i]); e != nil {
			t.Fatal(e)
		}
		if result := slotTestWait(t, ctx, s, ids[i]); result.State != "cancelled" {
			t.Fatal(result)
		}
		s.forget(ids[i])
		if i == 1 {
			blocked()
		}
	}
	if rows, e := s.list(ctx); e != nil || len(rows) != 5 {
		t.Fatal(rows, e)
	}
	result, e := z.event(ctx, zoneInput{Op: "select", Slot: 2})
	if e != nil || result["action"] != "selected" || result["slot"] != 2 {
		t.Fatal(result, e)
	}
}

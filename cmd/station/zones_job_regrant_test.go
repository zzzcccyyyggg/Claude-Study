package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

// Selecting another station in single-station mode asks the original worker
// for its busy state. A temporary lack of permission can hide completed jobs.
func TestStationJobRegrantSelection(t *testing.T) {
	for _, mode := range []string{"stay", "switch", "pause", "uncheck"} {
		t.Run(mode, func(t *testing.T) {
			f := vmRouteFlow(t, true)
			id, job := newJobRequest(f, false)
			s := f.z.slots[1]
			awaitCancelState(t, s, job, "done")
			wait := zoneInput{Op: "wait", ID: job}
			switch mode {
			case "pause":
				f.panel("POST", desktopOne+"settings", strings.Replace(ownerChoice, `"paused":false`, `"paused":true`, 1), 200)
			case "uncheck":
				f.panel("POST", desktopOne+"settings", strings.Replace(ownerChoice, `["task"]`, `[]`, 1), 200)
			default:
				f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
			}
			f.reject(wait)
			if mode != "stay" {
				f.send(zoneInput{Op: "select", Slot: 2}, "selected")
				f.send(zoneInput{Op: "select", Slot: 1}, "selected")
			}
			f.reject(wait)
			if mode == "pause" || mode == "uncheck" {
				f.panel("POST", desktopOne+"settings", ownerChoice, 200)
			} else {
				f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
			}
			rows := f.send(zoneInput{Op: "jobs"}, "jobs")["jobs"].([]proto.ActiveJob)
			if len(rows) != 1 || rows[0].ID != job || rows[0].State != "done" {
				t.Fatal("missing original job", rows)
			}
			got := f.send(wait, "completed")
			if got["job"] != job || got["state"] != "done" || got["id"] != id || got["slot"] != 1 || !slices.Equal(got["requests"].([]string), []string{"wait"}) {
				t.Fatal("expected one wait on the original submission", got)
			}
			f.reject(wait)
			if _, ok := s.checks[job]; ok {
				t.Fatal("collected job retained")
			}
		})
	}
}

func TestStationJobRegrantRetiredOwner(t *testing.T) {
	f := vmRouteFlow(t, true)
	_, job := newJobRequest(f, false)
	s := f.z.slots[1]
	awaitCancelState(t, s, job, "done")
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
	f.send(zoneInput{Op: "select", Slot: 2}, "selected")
	f.send(controlRoster("新联系人"), "roster")
	f.send(zoneInput{Op: "select", Slot: 1}, "selected")
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
	for _, owner := range []string{"新联系人", "主控"} {
		if owner == "主控" {
			f.send(controlRoster("主控"), "roster")
		}
		if got := f.send(zoneInput{Op: "jobs"}, "jobs")["jobs"].([]proto.ActiveJob); len(got) != 0 {
			t.Fatal("retired job listed", owner, got)
		}
		f.reject(zoneInput{Op: "wait", ID: job})
		f.reject(zoneInput{Op: "cancel", ID: job})
		if _, ok := s.checks[job]; ok {
			t.Fatal("recreated a retired binding", owner)
		}
	}
}

// Keep the job binding while hidden and verify the original bytes after
// regrant. A different station must never acquire the ability to collect.
func TestStationJobRegrantFile(t *testing.T) {
	ctx, s := localFileGuest(t)
	const name = "测试.txt"
	data := []byte("原始任务附件")
	req, err := s.launch(ctx, "ZIP打包", []labFile{{Name: name, Data: data}})
	if err != nil {
		t.Fatal(err)
	}
	awaitCancelState(t, s, req.ID, "done")
	if err = s.gateway.SetLocalVMFileTiers(nil); err != nil {
		t.Fatal(err)
	}
	if jobs, err := s.list(ctx); err != nil || len(jobs) != 0 {
		t.Fatal("hidden list", jobs, err)
	}
	if got, e := s.wait(ctx, req.ID); e == nil || got.File != nil || got.Text != "" {
		t.Fatal("unauthorized wait", got, e)
	}
	if _, e := s.cancel(ctx, req.ID); e == nil {
		t.Fatal("unauthorized cancellation")
	}
	if err = s.gateway.SetLocalVMFileTiers([]string{"task", "native"}); err != nil {
		t.Fatal(err)
	}
	_, other := localFileGuest(t)
	if got, e := other.wait(ctx, req.ID); e == nil || got.File != nil || other.seq != 0 {
		t.Fatal("cross-station collection")
	}
	got := slotTestWait(t, ctx, s, req.ID)
	if got.State != "done" || got.File == nil || !slices.Equal(got.Trace, []string{"wait", "get"}) {
		t.Fatal("lost file receipt", got.State, got.Trace)
	}
	archive, err := zip.NewReader(bytes.NewReader(got.File.Data), int64(len(got.File.Data)))
	if err != nil || len(archive.File) != 1 || archive.File[0].Name != name {
		t.Fatal("bad job archive", err)
	}
	in, err := archive.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	received, err := io.ReadAll(in)
	if err != nil || !bytes.Equal(received, data) {
		t.Fatal("wrong result", err)
	}
	s.forget(req.ID)
	if _, err = s.list(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.wait(ctx, req.ID); err == nil {
		t.Fatal("list recreated forgotten receipt")
	}
}

// A held file lane keeps the first worker occupied without relying on
// task duration or starting any real process.
func TestStationJobRegrantQueued(t *testing.T) {
	folder, cleanup, err := openStationFolder(stationToolset{})
	if err != nil {
		t.Fatal(err)
	}
	s := newSlot()
	s.cleanup = cleanup
	a, b := net.Pipe()
	go func() { defer b.Close(); s.done <- serveObserved(b, folder, nil, s.observed) }()
	if err = s.gateway.AttachLocal(a); err != nil {
		a.Close()
		<-s.done
		cleanup()
		t.Fatal(err)
	}
	defer s.close()
	cfg := station.Settings{MaxJobs: 1, Tiers: []string{"task"}}
	if err = s.applyPreferences(cfg); err != nil {
		t.Fatal(err)
	}
	barrier := &slotLaneBarrier{t.Context(), make(chan struct{}), make(chan struct{})}
	done := make(chan struct{})
	release, err := proto.NewMsg("fixture.folder", 0, station.FileSlice{Op: "release", Xfer: strings.Repeat("0", 32)})
	if err != nil {
		t.Fatal(err)
	}
	go func() { defer close(done); _, _ = folder.Handle(barrier, release) }()
	defer func() { close(barrier.resume); <-done }()
	select {
	case <-barrier.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("file lane did not start")
	}
	first, err := s.launch(t.Context(), "自检", nil)
	if err != nil || first.State != "running" {
		t.Fatal(first, err)
	}
	queued, err := s.launch(t.Context(), "自检", nil)
	if err != nil || queued.State != "queued" {
		t.Fatal(queued, err)
	}
	cfg.Paused = true
	if err = s.applyPreferences(cfg); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.list(t.Context()); err != nil || len(rows) != 0 {
		t.Fatal("paused list", rows, err)
	}
	cfg.Paused = false
	if err = s.applyPreferences(cfg); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{queued.ID, first.ID} {
		if v := slotTestWait(t, t.Context(), s, id); v.State != "cancelled" || v.File != nil || v.Text != "" {
			t.Fatal("expected cancelled", v.State)
		}
	}
}

func TestStationJobRegrantEviction(t *testing.T) {
	s := newSlot()
	const old = "retired-id"
	s.checks = map[string]slotJobCheck{old: {task: "文件校验"}}
	scratch, err := newReceiverScratch()
	if err != nil {
		t.Fatal(err)
	}
	s.receivers = map[string]receiverScratch{old: scratch}
	defer s.clearReceiver(old)
	s.gateway.State.Station = &proto.StationStatus{Tiers: []string{"task"}, Paused: true}
	if _, err := s.list(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(s.checks) != 1 || len(s.receivers) != 1 {
		t.Fatal("hidden record pruned")
	}
	s.gateway.State.Station.Paused = false
	for i := range station.FixedHistory {
		s.gateway.Jobs = append(s.gateway.Jobs, proto.ActiveJob{ID: fmt.Sprintf("new-%d", i), Task: "自检", State: "done"})
	}
	s.gateway.Jobs[0].ID = s.gateway.Jobs[1].ID
	if _, err := s.list(t.Context()); err == nil || len(s.checks) != 1 || len(s.receivers) != 1 {
		t.Fatal("bad list pruned a receipt")
	}
	s.gateway.Jobs[0].ID = "new-0"
	if rows, err := s.list(t.Context()); err != nil || len(rows) != station.FixedHistory {
		t.Fatal("incomplete history", err)
	}
	if len(s.checks) != 0 || len(s.receivers) != 0 {
		t.Fatal("expired record retained or new binding invented")
	}
	if _, err := os.Stat(scratch.dir); !os.IsNotExist(err) {
		t.Fatal("receiver scratch retained", err)
	}
}

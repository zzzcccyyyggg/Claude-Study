package main

import (
	"net"
	"slices"
	"testing"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
)

func TestPreferenceStationControls(t *testing.T) {
	s, e := openLocalSlot()
	if e != nil {
		t.Fatal(e)
	}
	defer s.close()
	cfg := station.Settings{Tiers: []string{"task", "script", "native"}, MaxJobs: 2, CPUPercent: 30, MemoryMB: 1536, FolderGB: 7}
	set := func() {
		t.Helper()
		if e := s.gateway.ApplyLocalPreferences(cfg); e != nil {
			t.Fatal(e)
		}
	}
	set()
	st := s.gateway.LocalStatus()
	if !st.Online || st.Paused || !slices.Equal(st.Station, []string{"task"}) || st.Workload == nil || st.Workload.MaxJobs != 2 || st.Workload.CPUPercent != 30 || st.Workload.MemoryMB != 1536 || st.LimitMB != 7*1024 {
		t.Fatal(st)
	}
	if e = s.gateway.ApplyLocalPreferences(station.Settings{Tiers: []string{"task", "task"}}); e == nil {
		t.Fatal("duplicate permission accepted")
	}
	if e = s.call(&labTask{}, gate.LocalPreferenceMessage, station.Settings{Paused: true}, &struct{}{}); e == nil {
		t.Fatal("control accessible as pc operation")
	}
	if s.gateway.LocalStatus().Paused {
		t.Fatal("unauthorized mutation")
	}
	for _, kind := range []string{"pause", "disconnect", "no-task"} {
		cfg.Tiers = []string{"task"}
		cfg.Paused = kind == "pause"
		cfg.Disconnected = kind == "disconnect"
		if kind == "no-task" {
			cfg.Tiers = []string{"script"}
		}
		set()
		st = s.gateway.LocalStatus()
		if !st.Online || len(st.Effective) != 0 {
			t.Fatal(kind, st)
		}
		if _, err := s.run(t.Context(), "自检", nil); err == nil {
			t.Fatal(kind, "admitted disabled task")
		}
		cfg.Paused = false
		cfg.Disconnected = false
		cfg.Tiers = []string{"task"}
		set()
		if got, err := s.run(t.Context(), "自检", nil); err != nil || got.State != "done" {
			t.Fatal(kind, got, err)
		}
	}
}

func TestPreferenceStationGuestPolicy(t *testing.T) {
	ctx, s := localFileGuest(t)
	all := []string{"task", "script", "native"}
	cfg := station.Settings{Tiers: all, MaxJobs: 1, VMWebSharing: true}
	set := func() {
		t.Helper()
		if err := s.gateway.ApplyLocalPreferences(cfg); err != nil {
			t.Fatal(err)
		}
	}
	set()
	if st := s.gateway.LocalStatus(); slices.Contains(st.Effective, "script") || st.VMWebSharing == nil || !*st.VMWebSharing {
		t.Fatal("server grant bypassed", st)
	}
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	cfg.Paused = true
	set()
	if st := s.gateway.LocalStatus(); !st.Paused || len(st.Effective) > 0 || st.VMState != "off" || st.StreamConnected {
		t.Fatal("pause did not power off", st)
	}
	cfg.Tiers = []string{"task"}
	set()
	if err := s.gateway.SetLocalVMFileTiers(all); err != nil {
		t.Fatal(err)
	}
	if err := s.configure(ctx, proto.WorkspaceRegion{Timezone: "UTC", Locale: "C.UTF-8"}); err != nil {
		t.Fatal(err)
	}
	cfg.Paused = false
	set()
	if st := s.gateway.LocalStatus(); !slices.Equal(st.Effective, []string{"task"}) || !slices.Equal(st.Set, all) || st.VMState != "off" {
		t.Fatal("owner boundary lost", st)
	}
	if _, err := s.vmFiles(ctx, "ensure", "", nil); err == nil {
		t.Fatal("native restored by policy alone")
	}
	cfg.Tiers = all
	set()
	if st := s.gateway.LocalStatus(); !slices.Equal(st.Effective, all) || st.VMState != "off" {
		t.Fatal("latest admin grants not preserved", st)
	}
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	cfg.Disconnected = true
	set()
	if st := s.gateway.LocalStatus(); st.VMState != "off" || len(st.Effective) != 0 {
		t.Fatal("disconnect", st)
	}
	if err := s.gateway.SetLocalVMFileTiers([]string{"task"}); err != nil {
		t.Fatal(err)
	}
	cfg.Disconnected = false
	set()
	if st := s.gateway.LocalStatus(); !slices.Equal(st.Effective, []string{"task"}) || st.VMState != "off" {
		t.Fatal("restored revoked grant", st)
	}
}

func TestPreferenceUnobservedStation(t *testing.T) {
	f, closeFolder, e := openStationFolder(stationToolset{})
	if e != nil {
		t.Fatal(e)
	}
	defer closeFolder()
	a, b := net.Pipe()
	done := make(chan error, 1)
	go func() { defer b.Close(); done <- serve(b, f, nil) }()
	r := &gate.Replay{State: gate.Snapshot{Paired: true, Caps: []string{"workspace-region"}}}
	if e = r.AttachLocal(a); e != nil {
		t.Fatal(e)
	}
	defer func() { r.Close(); <-done }()
	if e = r.ApplyLocalPreferences(station.Settings{Paused: true}); e == nil || r.LocalStatus().Paused {
		t.Fatal("ordinary connection accepted owner controls")
	}
}

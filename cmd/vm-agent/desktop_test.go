package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

func localDesktop(t *testing.T) (*desktop, net.Conn) {
	t.Helper()
	a, b := net.Pipe()
	s := proto.NewSession(a, proto.Negotiated{Version: 1}, time.Minute, 2*time.Minute)
	b.SetDeadline(time.Now().Add(5 * time.Second))
	t.Cleanup(func() { b.Close(); s.Close() })
	store, e := vmagent.OpenDiskProjects(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	st := proto.StationStatus{VMState: "off", Tiers: []string{"native"}}
	h := station.DesktopProfile{Region: proto.WorkspaceRegion{Timezone: "UTC", Locale: "en_US"}}
	return &desktop{region: h.Region, initial: st, power: station.NewPower(h, st, time.Now()), session: s, jobs: vmagent.NewLocalJobs(store, nil), projects: store, copies: map[string]context.CancelFunc{}}, b
}
func TestDesktopPowerPublication(t *testing.T) {
	d, c := localDesktop(t)
	for _, step := range []struct {
		action string
		states []string
	}{
		{"vm.ensure", []string{"starting", "running"}}, {"vm.ensure", nil},
		{"vm.stop", []string{"stopping", "off"}}, {"vm.stop", nil},
	} {
		req, _ := proto.NewMsg(step.action, 19, struct{}{})
		done := make(chan error, 1)
		go func() { done <- d.control(req) }()
		for _, state := range step.states {
			m, e := proto.ReadMsg(c)
			var v proto.StationStatus
			if e != nil || m.ID != 0 || m.T != "station.status" || m.Decode(&v) != nil || v.VMState != state {
				t.Fatal(m, e, v)
			}
		}
		m, e := proto.ReadMsg(c)
		if e != nil || m.T != "reply" || m.ID != 19 {
			t.Fatal(m, e)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

type heldCopy struct{ started chan struct{} }

func (f *heldCopy) Copy(ctx context.Context, _ bool, _ station.VMFileRequest) (station.VMFileResult, error) {
	close(f.started)
	<-ctx.Done()
	return station.VMFileResult{}, ctx.Err()
}
func (*heldCopy) AddedBytes() int64 { return 0 }
func (*heldCopy) Close() error      { return nil }
func TestLiveCopyCancellation(t *testing.T) {
	d, c := localDesktop(t)
	if _, e := d.power.Ensure(time.Now()); e != nil {
		t.Fatal(e)
	}
	f := &heldCopy{make(chan struct{})}
	d.files = f
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var wg sync.WaitGroup
	id := strings.Repeat("b", 32)
	copyReq, _ := proto.NewMsg("vm.files.get", 1, station.VMFileRequest{ID: id, Guest: "/home/dev/测试"})
	if e := d.fileRequest(ctx, copyReq, &wg); e != nil {
		t.Fatal(e)
	}
	select {
	case <-f.started:
	case <-time.After(time.Second):
		t.Fatal("copy did not start")
	}
	cancel, _ := proto.NewMsg("vm.files.cancel", 3, map[string]string{"id": id})
	stopReq, _ := proto.NewMsg("vm.stop", 2, struct{}{})
	done := make(chan error, 1)
	go func() {
		if e := d.fileRequest(ctx, copyReq, &wg); e != nil {
			done <- e
			return
		}
		if e := d.control(stopReq); e != nil {
			done <- e
			return
		}
		done <- d.fileRequest(ctx, cancel, &wg)
	}()
	for _, want := range []struct {
		id   uint64
		code string
	}{{1, "busy"}, {2, "busy"}, {3, ""}, {1, "cancelled"}} {
		m, e := proto.ReadMsg(c)
		var b struct {
			Code  string
			Found bool
		}
		if e != nil || m.Decode(&b) != nil || m.ID != want.id || b.Code != want.code || b.Found != (want.id == 3) {
			t.Fatal(m, e, b)
		}
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	wg.Wait()
	if len(d.copies) > 0 || d.power.State() != "running" {
		t.Fatal("bad state after cancel")
	}
}

func TestDesktopUpdatePropagatesIdleCancellation(t *testing.T) {
	d, _ := localDesktop(t)
	now := time.Now().Add(-6 * time.Minute)
	status := proto.StationStatus{VMState: "running", Tiers: []string{"native"}, Workload: &proto.Workload{MemoryMB: 4096, CPUPercent: 80, MaxJobs: 4}}
	profile := station.DesktopProfile{
		Host:   station.HostFacts{MemoryMB: 16384, CPUCount: 8, HasDisk: true, FreeBytes: 64 << 30},
		Region: proto.WorkspaceRegion{Timezone: "UTC", Locale: "en_US"},
	}
	d.power = station.NewPower(profile, status, now)
	minutes := 5
	if err := d.power.Save(station.VMResourcePatch{IdleMinutes: &minutes}, station.GuestActivity{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := d.update(ctx, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("update error=%v", err)
	}
	if d.power.State() != "running" {
		t.Fatalf("idle cancellation changed state to %q", d.power.State())
	}
}

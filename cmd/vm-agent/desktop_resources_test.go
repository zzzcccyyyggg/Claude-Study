package main

import (
	"net"
	"sync"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

func chargedDesktop(t *testing.T, state string) (*desktop, net.Conn) {
	t.Helper()
	return chargedDesktopFixture(t, state, 1536, []string{"task", "native"}, false, nil)
}

func chargedDesktopFixture(t *testing.T, state string, mb int, tiers []string, paused bool, idle *int) (*desktop, net.Conn) {
	t.Helper()
	d, peer := localDesktop(t)
	t.Cleanup(d.jobs.Close)
	area, err := vmagent.OpenFileArea(d.projects, -1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { area.Close() })
	folder, err := vmagent.OpenFolderService(area)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { folder.Close() })
	d.initial.Tiers, d.initial.Paused = tiers, paused
	d.initial.VMState = state
	d.initial.Workload = &proto.Workload{MaxJobs: 2, CPUPercent: 50, MemoryMB: mb}
	profile := station.DesktopProfile{Region: d.region, Host: station.HostFacts{CPUCount: 8, MemoryMB: 4096}}
	profile.Preferences.IdleMinutes = idle
	d.power = station.NewPower(profile, d.initial, time.Now().Add(-time.Hour))
	if err := d.attachFixed(folder); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.fixed.Close)
	t.Cleanup(func() {
		if d.guest != nil {
			d.guest.Close()
		}
	})
	return d, peer
}

func desktopFrames(t *testing.T, c net.Conn, run func() error, expected ...string) []proto.StationStatus {
	t.Helper()
	if err := c.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- run() }()
	var snapshots []proto.StationStatus
	for _, want := range expected {
		m, e := proto.ReadMsg(c)
		if e != nil {
			t.Fatal(want, e)
		}
		if want == "reply" || want == "error" {
			if m.T != want || m.ID == 0 {
				t.Fatal(want, m)
			}
			continue
		}
		var st proto.StationStatus
		if m.T != "station.status" || m.ID != 0 || m.Decode(&st) != nil || st.VMState != want {
			t.Fatal(want, m, st)
		}
		snapshots = append(snapshots, st)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return snapshots
}

func desktopFixed(t *testing.T, d *desktop, kind, id string) station.JobInfo {
	t.Helper()
	var body any = station.TaskAction{ID: id}
	if kind == "run" {
		body = station.TaskRequest{Task: "自检"}
	}
	req, _ := proto.NewMsg(kind, 3, body)
	m, e := d.fixed.Handle(t.Context(), req)
	var v station.JobInfo
	if e != nil || m.T != "reply" || m.Decode(&v) != nil || v.ID == "" || id != "" && id != v.ID {
		t.Fatal(m, e, v)
	}
	return v
}

func TestDesktopGuestInitialBudget(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		mb                      int
		native, paused, running bool
	}{
		{"empty", 512, true, false, false},
		{"partial", 1024, true, false, false},
		{"one-short", 1535, true, false, false},
		{"minimum", 1536, true, false, true},
		{"task-only", 1536, false, false, false},
		{"paused", 1536, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idle := 0
			tiers := []string{"task"}
			if tc.native {
				tiers = append(tiers, "native")
			}
			d, peer := chargedDesktopFixture(t, "running", tc.mb, tiers, tc.paused, &idle)
			want, charge := "off", 0
			if tc.running {
				want, charge = "running", 1536
			}
			desktopFrames(t, peer, func() error { return d.publishLocked(d.power.State()) }, want)
			if d.power.ReservedMB() != charge || (d.guest != nil) != tc.running {
				t.Fatalf("first publication reserved=%d guest=%v", d.power.ReservedMB(), d.guest != nil)
			}
			drop, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"task"}})
			var events []string
			if tc.running {
				events = []string{"stopping", "off"}
			}
			desktopFrames(t, peer, func() error { return d.applyPolicy(drop) }, events...)
			restore, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"task", "native"}})
			if err := d.applyPolicy(restore); err != nil || d.power.State() != "off" || d.guest != nil || d.power.ReservedMB() != 0 {
				t.Fatal("grant revived invalid allocation", err)
			}
			if tc.running {
				return
			}
			req, _ := proto.NewMsg("vm.ensure", 1, struct{}{})
			desktopFrames(t, peer, func() error { return d.control(req) }, "error")
			if d.power.State() != "off" || d.guest != nil || d.power.ReservedMB() != 0 {
				t.Fatal("failed boot charged the queue")
			}
			if !tc.paused {
				row := desktopFixed(t, d, "run", "")
				if row.State == "queued" {
					t.Fatal("offline guest blocked task", row)
				}
			}
		})
	}
}

// The replay accepts boot observations before it has attached a guest.
// Revocation must finish the transition even when the queue charge is zero.
func TestDesktopGuestRevokesUnchargedStartup(t *testing.T) {
	for _, initial := range []string{"starting", "configuring"} {
		t.Run(initial, func(t *testing.T) {
			d, peer := chargedDesktop(t, initial)
			publish := func() error { return d.publishLocked(d.power.State()) }
			desktopFrames(t, peer, publish, initial)
			if d.power.ReservedMB() != 0 || d.guest != nil {
				t.Fatal("unexpected allocation before startup")
			}

			drop, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"task"}})
			ensure, _ := proto.NewMsg("vm.ensure", 1, struct{}{})
			// The rejected request also makes an omitted shutdown visible
			// immediately, without waiting for a missing status frame.
			desktopFrames(t, peer, func() error {
				if err := d.applyPolicy(drop); err != nil {
					return err
				}
				return d.control(ensure)
			}, "stopping", "off", "error")
			if d.power.State() != "off" || d.power.ReservedMB() != 0 || d.guest != nil {
				t.Fatal("withdrawal left a guest transition active")
			}

			restore, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"task", "native"}})
			desktopFrames(t, peer, func() error {
				if err := d.applyPolicy(restore); err != nil {
					return err
				}
				return publish()
			}, "off")
			ensure.ID++
			desktopFrames(t, peer, func() error { return d.control(ensure) }, "starting", "running", "reply")
			if d.power.ReservedMB() != 1536 || d.guest == nil {
				t.Fatal("explicit boot did not reserve the guest")
			}
			row := desktopFixed(t, d, "run", "")
			if row.State != "queued" {
				t.Fatal("explicit boot did not charge the task queue", row)
			}
			if got := desktopFixed(t, d, "cancel", row.ID); got.State != "cancelled" {
				t.Fatal("lost queued task", got)
			}
		})
	}
}

// A revoked task can disappear from status before its worker has exited.
// Hold it inside the archive name mapper so neither scheduling nor a boot
// can use the slot early, even if the owner promptly restores permissions.
func TestDesktopGuestWaitsForHiddenWorker(t *testing.T) {
	d, peer := localDesktop(t)
	defer d.jobs.Close()
	defer func() {
		if d.guest != nil {
			d.guest.Close()
		}
	}()
	d.initial.Tiers = []string{"task", "native"}
	d.initial.Workload = &proto.Workload{MaxJobs: 1, CPUPercent: 50, MemoryMB: 1536}
	d.power = station.NewPower(station.DesktopProfile{Region: d.region}, d.initial, time.Now())
	area, err := vmagent.OpenFileArea(d.projects, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer area.Close()
	folder, err := vmagent.OpenFolderService(area)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	entered, hold := make(chan struct{}), make(chan struct{})
	folder.ArchivePath = func(name string) string {
		close(entered)
		<-hold
		return name
	}
	if err := d.attachFixed(folder); err != nil {
		t.Fatal(err)
	}
	defer d.fixed.Close()
	release := sync.OnceFunc(func() { close(hold) })
	defer release()
	run, _ := proto.NewMsg("run", 1, station.TaskRequest{Task: "ZIP打包", Args: []string{"素材/样本.txt"}})
	m, err := d.fixed.Handle(t.Context(), run)
	var first station.JobInfo
	if err != nil || m.T != "reply" || m.Decode(&first) != nil || first.State != "running" || first.ID == "" {
		t.Fatal("archive was not admitted", m, err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("archive worker did not start")
	}
	drop, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"native"}})
	if err := d.applyPolicy(drop); err != nil || len(d.fixed.List(false)) != 0 {
		t.Fatal("withdrawn task remained visible", err)
	}
	ensure, _ := proto.NewMsg("vm.ensure", 2, struct{}{})
	done := make(chan error, 1)
	go func() { done <- d.control(ensure) }()
	reply, err := proto.ReadMsg(peer)
	var detail proto.ErrorBody
	if err != nil || reply.T != "error" || reply.ID != ensure.ID || reply.Decode(&detail) != nil || detail.Code != "busy" {
		t.Fatal("the hidden worker must still block boot", reply, err)
	}
	if err := <-done; err != nil || d.power.ReservedMB() != 0 {
		t.Fatal("failed boot acquired a reservation", err)
	}
	restore, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"task", "native"}})
	if err := d.applyPolicy(restore); err != nil {
		t.Fatal(err)
	}
	if got := desktopFixed(t, d, "wait", first.ID); got.State != "cancelling" {
		t.Fatal("grant restarted the worker", got)
	}
	second := desktopFixed(t, d, "run", "")
	if second.State != "queued" || second.ID == first.ID {
		t.Fatal("the hidden worker lost its slot", second)
	}
	release()
	until := time.Now().Add(5 * time.Second)
	for _, item := range []struct{ id, want string }{{first.ID, "cancelled"}, {second.ID, "done"}} {
		for {
			got := desktopFixed(t, d, "wait", item.id)
			if got.State == item.want {
				break
			}
			if time.Now().After(until) {
				t.Fatal("worker failed to drain", got)
			}
			time.Sleep(time.Millisecond)
		}
	}
	ensure.ID = 4
	desktopFrames(t, peer, func() error { return d.control(ensure) }, "starting", "running", "reply")
}

func TestDesktopGuestBudget(t *testing.T) {
	for _, test := range []string{"cold", "idle", "revoke", "withdraw"} {
		t.Run(test, func(t *testing.T) {
			state := "running"
			if test == "cold" {
				state = "off"
			}
			d, peer := chargedDesktop(t, state)
			send := func(op string) func() error {
				req, _ := proto.NewMsg(op, 2, struct{}{})
				return func() error { return d.control(req) }
			}
			if test == "cold" {
				desktopFrames(t, peer, send("vm.ensure"), "starting", "running", "reply")
			}
			if test != "idle" {
				desktopFrames(t, peer, send("vm.ensure"), "reply")
			}
			row := desktopFixed(t, d, "run", "")
			st := desktopFrames(t, peer, func() error { return d.publishLocked("running") }, "running")[0]
			if row.State != "queued" || st.Queue != 1 || st.Workload.MaxJobs != 2 || len(st.Workload.Running) != 0 {
				t.Fatal(row, st)
			}
			want := "done"
			if test == "revoke" {
				apply := func(tiers []string, region *proto.WorkspaceRegion) {
					t.Helper()
					p, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: tiers, Region: region})
					if err := d.applyPolicy(p); err != nil {
						t.Fatal(err)
					}
				}
				apply([]string{"native"}, nil)
				apply([]string{"native", "task"}, &proto.WorkspaceRegion{Timezone: "Bad/Region", Locale: "en_US"})
				if len(d.fixed.List(false)) != 0 {
					t.Fatal("invalid region granted access")
				}
				apply([]string{"native", "task"}, nil)
				want = "cancelled"
			}
			if test == "withdraw" {
				region := &proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"}
				drop, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"task"}, Region: region})
				desktopFrames(t, peer, func() error { return d.applyPolicy(drop) }, "stopping", "off")
				if d.region != *region {
					t.Fatal("new region lost", d.region)
				}
				desktopFrames(t, peer, send("vm.ensure"), "error")
				restore, _ := proto.NewMsg("policy", 0, proto.Policy{Allowed: []string{"task", "native"}})
				if err := d.applyPolicy(restore); err != nil || d.power.State() != "off" {
					t.Fatal("unexpected boot on grant", err)
				}
			} else if test == "idle" {
				desktopFrames(t, peer, func() error { return d.update(t.Context(), false) }, "stopping", "off")
			} else {
				desktopFrames(t, peer, send("vm.stop"), "stopping", "off", "reply")
			}
			until := time.Now().Add(8 * time.Second)
			for {
				v := desktopFixed(t, d, "wait", row.ID)
				if v.State == want {
					break
				}
				if time.Now().After(until) || v.State != "running" {
					t.Fatal("release", v.State, want)
				}
				time.Sleep(time.Millisecond)
			}
			if d.power.ReservedMB() != 0 || len(d.fixed.List(false)) != 1 {
				t.Fatal("reservation or duplicate", d.fixed.List(false))
			}
		})
	}
}

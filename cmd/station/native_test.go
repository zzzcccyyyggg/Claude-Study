package main

import (
	"fmt"
	"net"
	"testing"
	"time"
	"wscompute/proto"
)

func packet(t *testing.T, kind string, id uint64, body any) proto.Msg {
	t.Helper()
	m, e := proto.NewMsg(kind, id, body)
	if e != nil {
		t.Fatal(e)
	}
	return m
}
func TestStationPolicyIntersection(t *testing.T) {
	var g grants
	full := proto.Policy{Allowed: []string{"native", "task", "script"}, Region: &proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"}}
	if _, e := g.apply(packet(t, "policy", 0, full)); e != nil {
		t.Fatal(e)
	}
	if g.allows(proto.Msg{T: "script"}) || !g.allows(proto.Msg{T: "vm.ensure"}) || !g.allows(proto.Msg{T: "run"}) {
		t.Fatal("profile")
	}
	full.Allowed = []string{"task"}
	if _, e := g.apply(packet(t, "policy", 0, full)); e != nil {
		t.Fatal(e)
	}
	if g.allows(packet(t, "cancel", 6, map[string]string{"id": "vm-aaaaaaaaaaaaaaaaaaaaaaaaaa"})) || !g.allows(proto.Msg{T: "ls"}) {
		t.Fatal("revoke")
	}
	full.Region.Timezone = "../bad"
	if _, e := g.apply(packet(t, "policy", 0, full)); e == nil || g.task || g.native {
		t.Fatal("invalid region")
	}
}
func TestStationNativeAdmission(t *testing.T) {
	l := &nativeLink{pending: map[uint64]string{}}
	st := proto.StationStatus{VMState: "off", Tiers: []string{"native"}, Workload: &proto.Workload{Running: []proto.ActiveJob{{ID: "guest"}}}}
	if !l.apply(packet(t, "station.status", 0, st)) {
		t.Fatal("initial")
	}
	if code, _ := l.reserve(proto.Msg{T: "exec", ID: 1}); code != "vm_off" {
		t.Fatal(code)
	}
	if code, _ := l.reserve(proto.Msg{T: "vm.ensure", ID: 1}); code != "" {
		t.Fatal(code)
	}
	if code, _ := l.reserve(proto.Msg{T: "vm.stop", ID: 1}); code != "badrequest" {
		t.Fatal(code)
	}
	if l.take(1) != "vm.ensure" || l.take(1) != "" {
		t.Fatal("repeat reply")
	}
	st.VMState = "running"
	l.apply(packet(t, "station.status", 0, st))
	view := proto.StationStatus{Workload: &proto.Workload{Running: []proto.ActiveJob{{ID: "local"}}}}
	l.overlay(&view)
	if view.VMState != "running" || len(view.Workload.Running) != 2 {
		t.Fatal(view)
	}
	for i := 1; i <= 64; i++ {
		if code, _ := l.reserve(proto.Msg{T: "exec.read", ID: uint64(i)}); code != "" {
			t.Fatal(code)
		}
	}
	if code, _ := l.reserve(proto.Msg{T: "exec.read", ID: 65}); code != "busy" {
		t.Fatal(code)
	}
	if len(l.disconnect()) != 64 || l.available() {
		t.Fatal("lost pending")
	}
	if l.apply(packet(t, "station.status", 0, st)) {
		t.Fatal("stale message revived disconnected guest")
	}
	l.overlay(&view)
	if view.VMState != "error" {
		t.Fatal(view)
	}
}

func TestStationStatusReceiptValidation(t *testing.T) {
	l := &nativeLink{pending: map[uint64]string{}}
	base := proto.StationStatus{
		VMState: "running", Tiers: []string{"native"}, UsedMB: 2, LimitMB: 8,
		Workload: &proto.Workload{MaxJobs: 4, CPUPercent: 50, MemoryMB: 2048,
			Running: []proto.ActiveJob{{ID: "guest", Task: "自检", State: "running"}}},
	}
	if !l.apply(packet(t, "station.status", 0, base)) {
		t.Fatal("valid status rejected")
	}
	for _, tc := range []struct {
		name string
		edit func(*proto.StationStatus)
	}{
		{"negative queue", func(s *proto.StationStatus) { s.Queue = -1 }},
		{"used over limit", func(s *proto.StationStatus) { s.UsedMB = 9 }},
		{"negative used", func(s *proto.StationStatus) { s.UsedMB = -1 }},
		{"jobs out of range", func(s *proto.StationStatus) { s.Workload.MaxJobs = 17 }},
		{"cpu out of range", func(s *proto.StationStatus) { s.Workload.CPUPercent = 9 }},
		{"memory out of range", func(s *proto.StationStatus) { s.Workload.MemoryMB = 511 }},
		{"too many active", func(s *proto.StationStatus) {
			s.Workload.Running = make([]proto.ActiveJob, 25)
			for i := range s.Workload.Running {
				s.Workload.Running[i].ID = fmt.Sprintf("job-%d", i)
			}
		}},
		{"duplicate active id", func(s *proto.StationStatus) {
			s.Workload.Running = append(s.Workload.Running, s.Workload.Running[0])
		}},
		{"unknown active state", func(s *proto.StationStatus) { s.Workload.Running[0].State = "done" }},
		{"empty active id", func(s *proto.StationStatus) { s.Workload.Running[0].ID = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := base
			copyWork := *base.Workload
			copyWork.Running = append([]proto.ActiveJob{}, base.Workload.Running...)
			bad.Workload = &copyWork
			tc.edit(&bad)
			if l.apply(packet(t, "station.status", 0, bad)) {
				t.Fatal("malformed status accepted", tc.name)
			}
			if l.state.VMState != base.VMState || l.state.UsedMB != base.UsedMB || l.state.Workload == nil ||
				len(l.state.Workload.Running) != 1 || l.state.Workload.Running[0].ID != "guest" {
				t.Fatal("malformed status replaced last good state", l.state)
			}
		})
	}
}

func TestStationDisconnectCompletesPending(t *testing.T) {
	x, y := net.Pipe()
	defer y.Close()
	a, b := net.Pipe()
	defer b.Close()
	client := proto.NewSession(b, proto.Negotiated{}, time.Second, 2*time.Second)
	defer client.Close()
	dst := proto.NewSession(a, proto.Negotiated{}, time.Second, 2*time.Second)
	defer dst.Close()
	n := &nativeLink{pending: map[uint64]string{99: "exec.read", 22: "vm.stop"}, session: proto.NewSession(x, proto.Negotiated{}, time.Second, 2*time.Second)}
	done := make(chan error, 1)
	go func() { done <- n.pump(dst, func() error { return dst.Send(proto.Msg{T: "station.status"}) }, nil) }()
	y.Close()
	m, e := client.Recv()
	if e != nil || m.T != "station.status" {
		t.Fatal(m, e)
	}
	seen := map[uint64]bool{}
	for i := 0; i < 2; i++ {
		m, e = client.Recv()
		var body proto.ErrorBody
		if e != nil || m.T != "error" || m.Decode(&body) != nil || body.Code != "offline" {
			t.Fatal(m, e)
		}
		seen[m.ID] = true
	}
	if !seen[22] || !seen[99] {
		t.Fatal(seen)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}

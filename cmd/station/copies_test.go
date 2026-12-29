package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
	"wscompute/mux"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// Exercise the real dispatcher, including policy and quota publication. Two
// private file trees and three memory pipes replace the external programs.
type copyFixture struct {
	t             *testing.T
	ctx           context.Context
	gate, control *proto.Session
	guest         *mux.Session
	area          *vmagent.FileArea
	desktop       string
}

func newCopyFixture(t *testing.T, caps ...string) *copyFixture {
	t.Helper()
	open := func(root string) *vmagent.FileArea {
		d, e := vmagent.OpenDiskProjects(root)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { d.Close() })
		a, e := vmagent.OpenFileArea(d, 4<<20)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { a.Close() })
		return a
	}
	home := t.TempDir()
	f, e := vmagent.OpenFolderService(open(home))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { f.Close() })
	remote := open(t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	local, peer := net.Pipe()
	ms := mux.New(local, mux.Config{Initiator: true})
	vm := mux.New(peer, mux.Config{})
	control, guest := net.Pipe()
	negotiated := proto.Negotiated{Version: 1, Caps: caps}
	n := &nativeLink{
		session: proto.NewSession(control, negotiated, time.Minute, 10*time.Second),
		streams: ms, pending: make(map[uint64]string),
		state: proto.StationStatus{VMState: "running", Tiers: []string{"native"}},
	}
	stationConn, gate := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- serve(stationConn, f, n) }()
	// Bound blocked stream reads as well as control requests if a check fails.
	p := &copyFixture{t: t, ctx: ctx, guest: vm, area: remote, desktop: filepath.Join(home, vmagent.DesktopDir)}
	stop := context.AfterFunc(ctx, func() { vm.Close(); ms.Close(); gate.Close(); guest.Close() })
	t.Cleanup(func() {
		stop()
		if p.gate != nil {
			p.gate.Close()
		} else {
			gate.Close()
		}
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(3 * time.Second):
			t.Error("station did not stop")
		}
		cancel()
		vm.Close()
		ms.Close()
		if p.control != nil {
			p.control.Close()
		} else {
			guest.Close()
		}
		n.session.Close()
	})
	h, e := proto.Handshake(gate, proto.Hello{Role: "gate", Min: 1, Max: 1, Caps: caps}, 3*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	p.gate = proto.NewSession(gate, h, time.Minute, 8*time.Second)
	p.control = proto.NewSession(guest, negotiated, time.Minute, 8*time.Second)
	var st proto.StationStatus
	if p.read("station.status", 0).Decode(&st) != nil || st.VMState != "running" || st.UsedMB != 0 {
		t.Fatal(st)
	}
	return p
}
func (p *copyFixture) send(kind string, id uint64, body any) {
	p.t.Helper()
	if e := p.gate.Send(packet(p.t, kind, id, body)); e != nil {
		p.t.Fatal(kind, id, e)
	}
}
func (p *copyFixture) read(kind string, id uint64) proto.Msg {
	p.t.Helper()
	m, e := p.gate.Recv()
	if e != nil || m.T != kind || m.ID != id {
		p.t.Fatal("want", kind, id, "got", m.T, m.ID, string(m.Body), e)
	}
	return m
}
func (p *copyFixture) failure(id uint64, code string) {
	p.t.Helper()
	var b proto.ErrorBody
	if p.read("error", id).Decode(&b) != nil || b.Code != code {
		p.t.Fatal(id, b, code)
	}
}
func (p *copyFixture) accept() *mux.Stream {
	p.t.Helper()
	s, e := p.guest.Accept(p.ctx)
	if e != nil {
		p.t.Fatal(e)
	}
	return s
}
func (p *copyFixture) hold(id uint64, q station.VMFileRequest) {
	p.t.Helper()
	p.send("vm.files.get", id, q)
	s := p.accept()
	p.t.Cleanup(func() { s.Close() })
	if s.Target() != "get.sized:"+q.Guest {
		p.t.Fatal(s.Target())
	}
	if e := s.Confirm(); e != nil {
		p.t.Fatal(e)
	}
	// The station sent FIN and now needs the length. No timing sleep or
	// competition with the completion path is needed to keep the copy active.
	if _, e := s.Read(make([]byte, 1)); e != io.EOF {
		p.t.Fatal(e)
	}
}
func (p *copyFixture) transfer() {
	p.t.Helper()
	s := p.accept()
	defer s.Close()
	if e := p.area.ServeGuestFile(p.ctx, s.Target(), s); e != nil {
		p.t.Fatal(e)
	}
}
func TestStationFileRequestLifecycle(t *testing.T) {
	p := newCopyFixture(t, "vm-files")
	get := station.VMFileRequest{ID: testToken, Guest: "/home/dev/测试.txt"}
	cancel := map[string]string{"id": testToken}
	p.hold(1, get)
	p.send("vm.files.get", 2, get)
	p.failure(2, "busy")
	p.send("vm.stop", 3, struct{}{})
	p.failure(3, "busy")
	p.send("vm.files.cancel", 4, cancel)
	// A cancellation acknowledgement and the worker's error can cross.
	replies := map[uint64]proto.Msg{}
	for range 2 {
		m, e := p.gate.Recv()
		if e != nil {
			t.Fatal(e)
		}
		replies[m.ID] = m
	}
	var b proto.ErrorBody
	var result map[string]bool
	if m := replies[1]; m.T != "error" || m.Decode(&b) != nil || b.Code != "cancelled" {
		t.Fatal(m, b)
	}
	if m := replies[4]; m.T != "reply" || m.Decode(&result) != nil || !result["found"] {
		t.Fatal(m, result)
	}
	p.send("vm.files.cancel", 5, cancel)
	result = nil
	if p.read("reply", 5).Decode(&result) != nil || len(result) != 1 || result["found"] {
		t.Fatal(result)
	}
	if _, ok := result["found"]; !ok {
		t.Fatal("missing found field")
	}

	p.send("vm.files.get", 6, get)
	p.transfer()
	p.failure(6, "copy")
	put := get
	put.Path = "素材/in.txt"
	if e := os.WriteFile(filepath.Join(p.desktop, put.Path), []byte("hello"), 0600); e != nil {
		t.Fatal(e)
	}
	p.send("vm.files.put", 7, put)
	p.transfer()
	var sent station.VMFileResult
	if p.read("reply", 7).Decode(&sent) != nil || sent.Path != get.Guest || sent.Bytes != 5 {
		t.Fatal(sent)
	}
	p.send("vm.files.get", 8, get)
	p.transfer()
	var st proto.StationStatus
	if p.read("station.status", 0).Decode(&st) != nil || st.UsedMB != 1 || st.VMState != "running" {
		t.Fatal(st)
	}
	var got station.VMFileResult
	if p.read("reply", 8).Decode(&got) != nil || got.Path != "成果/测试.txt" || got.Bytes != 5 || got.Renamed {
		t.Fatal(got)
	}
	if data, e := os.ReadFile(filepath.Join(p.desktop, got.Path)); e != nil || string(data) != "hello" {
		t.Fatal(e, string(data))
	}
	p.send("vm.stop", 9, struct{}{})
	if m, e := p.control.Recv(); e != nil || m.T != "vm.stop" || m.ID != 9 {
		t.Fatal(m, e)
	}
	if e := p.control.Send(packet(t, "reply", 9, struct{}{})); e != nil {
		t.Fatal(e)
	}
	p.read("reply", 9)
}
func TestStationFileRequestRevocation(t *testing.T) {
	p := newCopyFixture(t, "vm-files")
	q := station.VMFileRequest{ID: testToken, Guest: "/home/dev/x"}
	policy := func(tier string) {
		p.send("policy", 0, proto.Policy{Allowed: []string{tier}})
		m, e := p.control.Recv()
		var v proto.Policy
		if e != nil || m.T != "policy" || m.ID != 0 || m.Decode(&v) != nil || len(v.Allowed) != 1 || v.Allowed[0] != tier {
			t.Fatal(m, v, e)
		}
	}
	p.hold(1, q)
	policy("task")
	p.failure(1, "cancelled")
	p.send("vm.files.get", 2, q)
	p.failure(2, "disabled")
	policy("native")
	p.hold(3, q)
	if e := p.control.Send(packet(t, "station.status", 0, proto.StationStatus{VMState: "off", Tiers: []string{"native"}})); e != nil {
		t.Fatal(e)
	}
	var off, cancelled bool
	for range 2 {
		m, e := p.gate.Recv()
		if e != nil {
			t.Fatal(e)
		}
		switch m.ID {
		case 0:
			var st proto.StationStatus
			off = m.T == "station.status" && m.Decode(&st) == nil && st.VMState == "off" && st.UsedMB == 0
		case 3:
			var b proto.ErrorBody
			cancelled = m.T == "error" && m.Decode(&b) == nil && b.Code == "cancelled"
		}
	}
	if !off || !cancelled {
		t.Fatal(off, cancelled)
	}
	p.send("vm.files.get", 4, q)
	p.failure(4, "vm_off")
}
func TestStationFileRequestLimit(t *testing.T) {
	p := newCopyFixture(t, "vm-files")
	q := station.VMFileRequest{ID: testToken, Guest: "/home/dev/x"}
	p.hold(1, q)
	// One stream owns the lane. Queued copies also count against the limit.
	for i := uint64(2); i <= 17; i++ {
		q.ID = fmt.Sprintf("%032x", i)
		p.send("vm.files.get", i, q)
	}
	p.failure(17, "busy")
	p.send("policy", 0, proto.Policy{})
	if m, e := p.control.Recv(); e != nil || m.T != "policy" {
		t.Fatal(m, e)
	}
	seen := map[uint64]bool{}
	for range 16 {
		m, e := p.gate.Recv()
		var b proto.ErrorBody
		if e != nil || m.ID < 1 || m.ID > 16 || seen[m.ID] || m.T != "error" || m.Decode(&b) != nil || b.Code != "cancelled" {
			t.Fatal(m, b, e)
		}
		seen[m.ID] = true
	}
}

func TestStationFileRequestAdmission(t *testing.T) {
	p := newCopyFixture(t, "stream")
	q := station.VMFileRequest{ID: testToken, Guest: "/home/dev/x"}
	p.send("vm.files.get", 1, q)
	p.failure(1, "vm_off")
	p.send("vm.files.get", 0, q)
	p.failure(0, "badrequest")
	p.send("vm.files.cancel", 2, map[string]string{"id": "invalid"})
	p.failure(2, "badrequest")
}

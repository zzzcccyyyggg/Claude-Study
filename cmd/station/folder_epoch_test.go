package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"slices"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

const testToken = "0123456789abcdef0123456789abcdef"

func TestFolderGrantEpoch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := fileAuthority{session: ctx}
	a.setPolicy(grants{native: true})
	m := proto.Msg{T: "mv"}
	if _, ok := a.request(m); ok {
		t.Fatal("no local native tier")
	}
	a.setNative(true)
	old, ok := a.request(m)
	if !ok {
		t.Fatal("no initial grant")
	}
	a.setNative(false)
	a.setNative(true)
	next, ok := a.request(m)
	if !ok || old.ctx.Err() == nil || next.ctx.Err() != nil {
		t.Fatal("old request revived")
	}
	a.setPolicy(grants{task: true})
	a.setNative(false)
	if next.ctx.Err() != nil {
		t.Fatal("task still grants access")
	}
	a.setPolicy(grants{})
	if next.ctx.Err() == nil {
		t.Fatal("pending request not cancelled")
	}
	if _, ok := a.request(m); ok {
		t.Fatal("no tier")
	}
	cleanup := packet(t, "fixture.folder", 3, station.FileSlice{Op: "release", Xfer: testToken})
	req, ok := a.request(cleanup)
	if !ok || req.ctx.Err() != nil || !(grants{}).allows(cleanup) {
		t.Fatal("cleanup blocked")
	}
	for _, body := range []string{
		`{"op":"release"}`,
		`{"op":"release","xfer":"bad"}`,
		`{"op":"release","xfer":"` + testToken + `","data":""}`,
		`{"op":"commit","op":"release","xfer":"` + testToken + `"}`,
		`{"op":"release","xfer":"` + testToken + `"}{}`,
	} {
		msg := proto.Msg{T: "fixture.folder", Body: []byte(body)}
		if _, ok := a.request(msg); ok || (grants{}).allows(msg) {
			t.Fatal(body)
		}
	}
	cancel()
	if req.ctx.Err() == nil {
		t.Fatal("release outlived session")
	}
}

func TestGuestTierWithdrawalAndPause(t *testing.T) {
	n := &nativeLink{pending: map[uint64]string{}}
	for _, phase := range []string{"available", "withdrawn", "available", "paused", "available"} {
		st := proto.StationStatus{VMState: "running", Tiers: []string{"native"}, Paused: phase == "paused"}
		if phase == "withdrawn" {
			st.Tiers = nil
		}
		if !n.apply(packet(t, "station.status", 0, st)) {
			t.Fatal(phase)
		}
		view := proto.StationStatus{Tiers: []string{"task"}, Workload: &proto.Workload{}}
		n.overlay(&view)
		code, _ := n.reserve(proto.Msg{T: "exec", ID: 1})
		ready := phase == "available"
		if n.available() != ready || (code == "") != ready || slices.Contains(view.Tiers, "native") != ready || (view.VMState == "running") != ready || !slices.Contains(view.Tiers, "task") {
			t.Fatal(phase, code, view)
		}
		n.take(1)
	}
}
func TestRevokeReleaseResumeAndCommitStatus(t *testing.T) {
	disk, e := vmagent.OpenDiskProjects(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer disk.Close()
	area, e := vmagent.OpenFileArea(disk, 4<<20)
	if e != nil {
		t.Fatal(e)
	}
	defer area.Close()
	folder, e := vmagent.OpenFolderService(area)
	if e != nil {
		t.Fatal(e)
	}
	defer folder.Close()
	c, peer := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- serve(c, folder, nil) }()
	defer func() {
		peer.Close()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(3 * time.Second):
			t.Error("station did not stop")
		}
	}()
	if _, e = proto.Handshake(peer, proto.Hello{Role: "gate", Min: 1, Max: 1}, 3*time.Second); e != nil {
		t.Fatal(e)
	}
	peer.SetDeadline(time.Now().Add(4 * time.Second))
	read := func(kind string, id uint64) proto.Msg {
		t.Helper()
		m, e := proto.ReadMsg(peer)
		if e != nil || m.T != kind || m.ID != id {
			t.Fatal(kind, id, m.T, m.ID, e, string(m.Body))
		}
		return m
	}
	send := func(kind string, id uint64, q any) {
		t.Helper()
		if e := proto.WriteMsg(peer, packet(t, kind, id, q)); e != nil {
			t.Fatal(e)
		}
	}
	read("station.status", 0)
	payload := make([]byte, station.InlineBytes+1)
	sha := fmt.Sprintf("%x", sha256.Sum256(payload))
	q := proto.PutReq{Path: "素材/分块.dat", Size: int64(len(payload)), Sha256: sha, Xfer: testToken}
	send("put", 1, q)
	read("station.status", 0)
	read("reply", 1)
	send("policy", 0, proto.Policy{})
	send("fixture.folder", 2, station.FileSlice{Op: "commit", Xfer: testToken})
	read("error", 2)
	send("fixture.folder", 3, station.FileSlice{Op: "release", Xfer: testToken})
	read("reply", 3)
	send("policy", 0, proto.Policy{Allowed: []string{"task"}})
	send("put", 4, q)
	read("station.status", 0)
	read("reply", 4)
	send("fixture.folder", 5, station.FileSlice{Op: "write", Xfer: testToken, Data: payload, SHA256: sha})
	read("reply", 5)
	send("fixture.folder", 6, station.FileSlice{Op: "commit", Xfer: testToken})
	var st proto.StationStatus
	if e := read("station.status", 0).Decode(&st); e != nil || st.UsedMB != 1 {
		t.Fatal(st, e)
	}
	read("reply", 6)
}

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"wscompute/mux"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

func zoneGuestTestLink(t *testing.T) (*nativeLink, func()) {
	t.Helper()
	n, closeGuest, err := openZoneVMGuest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeGuest)
	if !n.available() || n.state.VMState != "off" || !slices.Equal(n.session.Caps, []string{"stream", "workspace-region", "vm-project-sync", "vm-toolchain", "vm-files", "vm-port"}) {
		t.Fatal(n.state, n.session.Caps)
	}
	return n, closeGuest
}

func TestZoneVMGuestCheckRequestUsesLocalExecWhitelist(t *testing.T) {
	g := &zoneVMGuest{}
	for _, tc := range []struct {
		name string
		argv []string
		want bool
	}{
		{name: "pwd", argv: []string{"pwd"}, want: true},
		{name: "echo", argv: []string{"echo", "hello"}, want: true},
		{name: "shell", argv: []string{"sh", "-c", "echo unsafe"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := station.NativeCommand{Argv: tc.argv}
			m, err := proto.NewMsg("exec", 1, body)
			if err != nil {
				t.Fatal(err)
			}
			if got := g.checkRequest(m); got != tc.want {
				t.Fatalf("checkRequest(%s)=%v want %v", tc.name, got, tc.want)
			}
		})
	}
}

// Drive the same control stream used by nativeLink.pump. No status may
// overtake a reply or appear for an idempotent power request.
func zoneGuestControl(t *testing.T, n *nativeLink, kind string, body any, code string, states ...string) {
	t.Helper()
	if err := n.session.Send(packet(t, kind, 8, body)); err != nil {
		t.Fatal(err)
	}
	for _, want := range states {
		got, err := n.session.Recv()
		if err != nil || !n.apply(got) || n.state.VMState != want {
			t.Fatal(want, got, err)
		}
	}
	m, err := n.session.Recv()
	if err != nil || m.ID != 8 {
		t.Fatal(m, err)
	}
	if code != "" {
		var failure proto.ErrorBody
		if m.T != "error" || m.Decode(&failure) != nil || failure.Code != code {
			t.Fatal(m, failure, code)
		}
	} else if m.T != "reply" || string(m.Body) != "{}" {
		t.Fatal(m)
	}
}

func TestZoneVMGuestControlAndPolicy(t *testing.T) {
	n, _ := zoneGuestTestLink(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	set := func(native bool, region *proto.WorkspaceRegion) {
		allowed := []string{"task"}
		if native {
			allowed = append(allowed, "native")
		}
		if err := n.applyPolicy(packet(t, "policy", 0, proto.Policy{Allowed: allowed, Region: region})); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(target string) {
		t.Helper()
		st, e := n.streams.Open(ctx, target)
		var failure *mux.RefusedError
		if st != nil || !errors.As(e, &failure) {
			t.Fatal(target, st, e)
		}
	}
	refused("put.atomic:4:/home/dev/未开机")
	set(true, &proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"})
	zoneGuestControl(t, n, "vm.stop", struct{}{}, "")
	zoneGuestControl(t, n, "vm.ensure", map[string]bool{"other": true}, "badrequest")
	zoneGuestControl(t, n, "vm.ensure", struct{}{}, "", "starting", "running")
	zoneGuestControl(t, n, "vm.ensure", struct{}{}, "")
	set(true, &proto.WorkspaceRegion{Timezone: "UTC", Locale: "C.UTF-8"})
	zoneGuestControl(t, n, "vm.ensure", struct{}{}, "", "configuring", "running")
	zoneGuestControl(t, n, "sync.project", struct{}{}, "bad_request")
	zoneGuestControl(t, n, "toolchain", struct{}{}, "bad_request")
	zoneGuestControl(t, n, "exec.read", struct{}{}, "bad_request")
	for _, op := range []string{"exec", "exec.start", "exec.signal", "wait", "cancel", "toolchain.start", "vm.desktop.open"} {
		zoneGuestControl(t, n, op, struct{}{}, "disabled")
	}
	for _, bad := range []string{"put.atomic:1:/home/dev/../x", "get.sized:/home/dev/.pc/private", "put.atomic:1:/tmp/a", "other",
		"get.sized:/home/dev/.pc/offline-tools/tools-fixture.json", "put.atomic:1:/home/dev/.pc/offline-tools/tools-fixture.json"} {
		refused(bad)
	}
	stream, err := n.streams.Open(ctx, "put.atomic:8:/home/dev/半份")
	if err != nil {
		t.Fatal(err)
	}
	if _, e := stream.Write([]byte("abc")); e != nil {
		t.Fatal(e)
	}
	zoneGuestControl(t, n, "vm.stop", struct{}{}, "busy")
	set(false, &proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"})
	zoneGuestControl(t, n, "vm.ensure", struct{}{}, "disabled", "stopping", "off")
	zoneGuestControl(t, n, "toolchain", map[string]string{"op": "list"}, "disabled")
	zoneGuestControl(t, n, "exec.read", map[string]string{"id": "vm-abcdefghijklmnopqrstuvwxyz"}, "disabled")
	if _, e := stream.Read(make([]byte, 1)); e == nil || errors.Is(e, io.EOF) {
		t.Fatal("revoked transfer did not reset", e)
	}
	refused("put.atomic:1:/home/dev/已撤销")
	set(true, nil)
	zoneGuestControl(t, n, "vm.ensure", struct{}{}, "", "starting", "running")
	refused("get.sized:/home/dev/半份")
	zoneGuestControl(t, n, "vm.stop", struct{}{}, "", "stopping", "off")
}

func TestZoneVMGuestRetainsOnlyItsOwnDisk(t *testing.T) {
	diskRootForTest := t.TempDir()
	d, err := vmagent.OpenDiskProjects(diskRootForTest)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	a, err := vmagent.OpenFileArea(d, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	f, err := vmagent.OpenFolderService(a)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n, _ := zoneGuestTestLink(t)
	second, _ := zoneGuestTestLink(t)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	zoneGuestControl(t, n, "vm.ensure", struct{}{}, "", "starting", "running")
	zoneGuestControl(t, second, "vm.ensure", struct{}{}, "", "starting", "running")
	q := station.VMFileRequest{ID: "00112233445566778899aabbccddeeff", Guest: "/home/dev/夹具/入件.txt"}
	desktop := filepath.Join(diskRootForTest, vmagent.DesktopDir)
	put := func(data []byte) {
		t.Helper()
		req := q
		req.Path = "素材/样本.txt"
		if err := os.WriteFile(filepath.Join(desktop, req.Path), data, 0600); err != nil {
			t.Fatal(err)
		}
		result, e := f.CopyStream(ctx, n.streams, true, req)
		if e != nil || result.Path != req.Guest || result.Bytes != int64(len(data)) {
			t.Fatal(result, e)
		}
	}
	get := func(i int, want []byte) {
		t.Helper()
		result, e := f.CopyStream(ctx, n.streams, false, q)
		if e != nil || result.Bytes != int64(len(want)) || result.Renamed != (i > 0) ||
			!vmResultMatches(q.Guest, vmCopyReceipt{Path: result.Path, Renamed: result.Renamed}) {
			t.Fatal(result, e)
		}
		data, e := os.ReadFile(filepath.Join(desktop, result.Path))
		if e != nil || !bytes.Equal(data, want) {
			t.Fatal("wrong content", len(data), e)
		}
	}
	first := bytes.Repeat([]byte("original-"), 64000)
	put(first)
	zoneGuestControl(t, n, "vm.stop", struct{}{}, "", "stopping", "off")
	if _, err := f.CopyStream(ctx, n.streams, false, q); err == nil {
		t.Fatal("read while powered off")
	}
	if _, err := f.CopyStream(ctx, second.streams, false, q); err == nil {
		t.Fatal("cross-station read")
	}
	zoneGuestControl(t, n, "vm.ensure", struct{}{}, "", "starting", "running")
	get(0, first)
	put([]byte("updated"))
	get(1, []byte("updated"))
	put(nil)
	get(2, nil)
	zoneGuestControl(t, n, "vm.stop", struct{}{}, "", "stopping", "off")
	old, e := os.ReadFile(filepath.Join(desktop, "成果", "入件.txt"))
	if e != nil || !bytes.Equal(old, first) {
		t.Fatal("previous output overwritten", e)
	}
}

func TestZoneVMGuestFixedQueueAlongsideFiles(t *testing.T) {
	s, err := openSlotWithVM("")
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if list, e := s.list(ctx); e != nil || len(list) != 0 {
		t.Fatal("initial list", list, e)
	}
	control := func(mode, state string) {
		t.Helper()
		task, e := s.vmFiles(ctx, mode, "", nil)
		if e != nil || task.State != state {
			t.Fatal(mode, task.Trace, e)
		}
	}
	control("ensure", "running")
	job, e := s.run(ctx, "自检", nil)
	if e != nil || job.State != "done" || job.ID == "" {
		t.Fatal(job, e)
	}
	check := func() {
		t.Helper()
		list, e := s.list(ctx)
		if e != nil || len(list) != 1 || list[0].ID != job.ID || list[0].Task != "自检" || list[0].State != "done" {
			t.Fatal("fixed job not preserved", list, e)
		}
	}
	check()
	data := []byte("round trip in one station")
	for range 4 {
		file := "批次/样本.txt"
		put, e := s.vmFiles(ctx, "put", file, data)
		if e != nil || put.State != "done" {
			t.Fatal(put.Trace, e)
		}
		control("stop", "off")
		check()
		control("ensure", "running")
		got, e := s.vmFiles(ctx, "get", file, nil)
		if e != nil || got.File == nil || !bytes.Equal(got.File.Data, data) {
			t.Fatal(got.Trace, e)
		}
		check()
	}
}

func TestZoneVMGuestCloseInFlight(t *testing.T) {
	dir := t.TempDir()
	for _, k := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(k, dir)
	}
	n, closeGuest := zoneGuestTestLink(t)
	roots, e := filepath.Glob(filepath.Join(dir, "zones-guest-*"))
	if e != nil || len(roots) != 1 {
		t.Fatal(roots, e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	zoneGuestControl(t, n, "vm.ensure", struct{}{}, "", "starting", "running")
	var opened []*mux.Stream
	for _, name := range []string{"a", "b", "c"} {
		st, e := n.streams.Open(ctx, "put.atomic:100:/home/dev/"+name)
		if e != nil {
			t.Fatal(e)
		}
		opened = append(opened, st)
	}
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(closeGuest)
		}
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("blocked guest cleanup")
	}
	select {
	case <-n.session.Done():
	default:
		t.Fatal("control still live")
	}
	for _, st := range opened {
		if _, err := st.Write([]byte("x")); err == nil {
			t.Fatal("transfer still live")
		}
	}
	if _, e = os.Stat(roots[0]); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("guest directory not removed", e)
	}
}

func TestZoneVMGuestPolicyBeforeNextFile(t *testing.T) {
	n, _ := zoneGuestTestLink(t)
	zoneGuestControl(t, n, "vm.ensure", struct{}{}, "", "starting", "running")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const target = "put.atomic:1:/home/dev/permission.bin"
	set := func(tiers ...string) {
		t.Helper()
		if err := n.applyPolicy(packet(t, "policy", 0, proto.Policy{Allowed: tiers})); err != nil {
			t.Fatal(err)
		}
	}
	// No intervening control request may be needed to flush a policy.
	for i := range 20 {
		set("task")
		s, err := n.streams.Open(ctx, target)
		var refused *mux.RefusedError
		if s != nil || !errors.As(err, &refused) {
			t.Fatal("revoked", i, err)
		}
		set("task", "native")
		s, err = n.streams.Open(ctx, target)
		if s != nil || !errors.As(err, &refused) {
			t.Fatal("regrant started a stopped guest", i, err)
		}
		zoneGuestControl(t, n, "vm.ensure", struct{}{}, "", "stopping", "off", "starting", "running")
		s, err = n.streams.Open(ctx, target)
		if err != nil {
			t.Fatal("restored", i, err)
		}
		data := []byte{byte(i)}
		sum := sha256.Sum256(data)
		if _, err := s.Write(append(data, sum[:]...)); err != nil {
			t.Fatal(err)
		}
		if err := s.CloseWrite(); err != nil {
			t.Fatal(err)
		}
		ack, err := io.ReadAll(s)
		s.Close()
		if err != nil || string(ack) != "{\"size\":1}\n" {
			t.Fatal(i, string(ack), err)
		}
	}
}

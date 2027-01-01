package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"wscompute/gate"
	"wscompute/mux"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

// The ordinary tests and the opt-in scale harness use the same actual PC
// and gate handlers and the same disk-backed folder service. Only the
// transport between them is local. No network, account, or installed VM.
func newTransferPipe(t *testing.T, base string, quota int64, observe func(proto.Msg, proto.Msg)) *client {
	t.Helper()
	return newTransferPipeWithGuest(t, base, "", quota, observe)
}

func newTransferPipeWithGuest(t *testing.T, base, guest string, quota int64, observe func(proto.Msg, proto.Msg)) *client {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	disk, err := vmagent.OpenDiskProjects(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = disk.Close() })
	area, err := vmagent.OpenFileArea(disk, quota)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = area.Close() })
	folder, err := vmagent.OpenFolderService(area)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = folder.Close() })
	tiers := []string{"task", "native"}
	caps := []string{"stream", "workspace-region", "vm-files"}
	replay := &gate.Replay{State: gate.Snapshot{Paired: true, Caps: caps, Policy: gate.PolicyFile{Set: tiers, Server: tiers}}}
	a, b := net.Pipe()
	t.Cleanup(func() { _ = b.Close(); replay.Close() })
	attached := make(chan error, 1)
	go func() { attached <- replay.AttachLocal(a) }()
	agreement, err := proto.Handshake(b, proto.Hello{Role: "station", Min: 1, Max: 1, Caps: caps}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	sess := proto.NewSession(b, agreement, 0, 0)
	status, err := proto.NewMsg("station.status", 0, proto.StationStatus{Tiers: tiers, VMState: "running", LimitMB: quota >> 20})
	if err != nil || sess.Send(status) != nil {
		t.Fatal("station status", err)
	}
	if err = <-attached; err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var files *mux.Session
	if guest != "" {
		out, err := vmagent.OpenDiskProjects(guest)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = out.Close() })
		area, err := vmagent.OpenFileArea(out, -1)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = area.Close() })
		l, r := net.Pipe()
		files = mux.New(l, mux.Config{Initiator: true})
		peer := mux.New(r, mux.Config{})
		t.Cleanup(func() { files.Close(); peer.Close() })
		wg.Go(func() {
			for {
				stream, e := peer.Accept(ctx)
				if e != nil {
					return
				}
				e = area.ServeGuestFile(ctx, stream.Target(), stream)
				stream.Close()
				if e != nil && ctx.Err() == nil {
					t.Errorf("guest stream: %v", e)
				}
			}
		})
	}
	// Keep consuming heartbeat frames when a large commit is hashing.
	pending := make(chan proto.Msg, 8)
	wg.Go(func() {
		defer close(pending)
		for {
			req, err := sess.Recv()
			if err != nil {
				return
			}
			select {
			case pending <- req:
			case <-ctx.Done():
				return
			}
		}
	})
	wg.Go(func() {
		for req := range pending {
			var reply proto.Msg
			var err error
			if files != nil && (req.T == "vm.files.put" || req.T == "vm.files.get") {
				q, e := station.DecodeFileRequest(req.T, req.Body)
				if e != nil {
					t.Errorf("vm request: %v", e)
					return
				}
				result, e := folder.CopyStream(ctx, files, req.T == "vm.files.put", q)
				if e == nil {
					reply, err = proto.NewMsg("reply", req.ID, result)
				} else {
					body := proto.ErrorBody{Code: "copy", Msg: e.Error()}
					if v, ok := e.(*vmproto.Error); ok {
						body.Code = v.Code
					}
					reply, err = proto.NewMsg("error", req.ID, body)
				}
			} else {
				reply, err = folder.HandleWithProgress(ctx, req, sess.Send)
			}
			if err != nil {
				return
			}
			if observe != nil {
				observe(req, reply)
			}
			if sess.Send(reply) != nil {
				return
			}
		}
	})
	t.Cleanup(func() { cancel(); _ = sess.Close(); wg.Wait() })
	conn, stop := replay.OpenLocalPC(ctx)
	t.Cleanup(stop)
	cli := &client{conn: conn}
	cli.openLane = func(token string, lane int) (net.Conn, error) {
		data, join := replay.OpenLocalPC(ctx)
		t.Cleanup(join)
		if err := transferFrame(data, "xfer.pc", proto.XferAttach{Xfer: token, N: lane}); err != nil {
			join()
			return nil, err
		}
		return data, nil
	}
	return cli
}

func TestTransferSetupFailureReturnsLease(t *testing.T) {
	base, root := t.TempDir(), t.TempDir()
	released := make(chan struct{}, 4)
	c := newTransferPipe(t, base, 64<<20, func(q, r proto.Msg) {
		if q.T != "fixture.folder" || r.T != "reply" {
			return
		}
		var op struct {
			Op string `json:"op"`
		}
		if q.Decode(&op) == nil && op.Op == "release" {
			released <- struct{}{}
		}
	})
	body := bytes.Repeat([]byte("a"), station.InlineBytes+10)
	target := filepath.Join(root, "out")
	if err := os.WriteFile(filepath.Join(base, vmagent.DesktopDir, "素材", "file.bin"), body, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target+partialSuffix+".json", []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := runGet(c, []string{"素材/file.bin", target}, true); err == nil {
			t.Fatal("accepted broken sidecar")
		}
		select {
		case <-released:
		case <-time.After(10 * time.Second):
			t.Fatal("station held an idle transfer")
		}
	}
	requireLocalBytes(t, target+partialSuffix+".json", "broken")
	if e := runGet(c, []string{"素材/file.bin", target + ".other"}, true); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(target + ".other")
	if e != nil || !bytes.Equal(b, body) {
		t.Fatal("next request failed", e)
	}
}

func TestTransferPipeViaGuest(t *testing.T) {
	base, guest, local := t.TempDir(), t.TempDir(), t.TempDir()
	c := newTransferPipeWithGuest(t, base, guest, 64<<20, nil)
	data := bytes.Repeat([]byte("offline"), 100017)
	src, dst := filepath.Join(local, "in"), filepath.Join(local, "received")
	if e := os.WriteFile(src, data, 0600); e != nil {
		t.Fatal(e)
	}
	if e := runPut(c, []string{src, "素材/a.bin"}, true); e != nil {
		t.Fatal(e)
	}
	if e := runVMFile(c, "put", []string{"素材/a.bin", "work/result.bin"}, true); e != nil {
		t.Fatal(e)
	}
	if e := runVMFile(c, "get", []string{"work/result.bin"}, true); e != nil {
		t.Fatal(e)
	}
	if e := runGet(c, []string{"成果/result.bin", dst}, true); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{dst, filepath.Join(guest, "work", "result.bin"), filepath.Join(base, vmagent.DesktopDir, "成果", "result.bin")} {
		b, e := os.ReadFile(p)
		if e != nil || !bytes.Equal(data, b) {
			t.Fatal(p, len(b), e)
		}
	}
}

type dropUploadAck struct {
	net.Conn
	dropped *atomic.Bool
}

func (c dropUploadAck) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	// A real ack has started arriving, so the station has definitely
	// finished and flushed the block. Discard it before PC can parse it.
	if n > 0 && c.dropped.CompareAndSwap(false, true) {
		c.Conn.Close()
		return 0, io.EOF
	}
	return n, err
}

func TestTransferPipeLostAck(t *testing.T) {
	var dropped atomic.Bool
	var commits, blocks atomic.Int32
	base := t.TempDir()
	c := newTransferPipe(t, base, 64<<20, func(req, reply proto.Msg) {
		if req.T != "fixture.folder" || reply.T != "reply" {
			return
		}
		var s struct {
			Op  string `json:"op"`
			SHA string `json:"sha256"`
		}
		if req.Decode(&s) == nil {
			if s.Op == "commit" {
				commits.Add(1)
			}
			if s.Op == "write" && s.SHA != "" {
				blocks.Add(1)
			}
		}
	})
	open := c.openLane
	c.openLane = func(token string, i int) (net.Conn, error) {
		l, e := open(token, i)
		if e != nil {
			return nil, e
		}
		return dropUploadAck{l, &dropped}, nil
	}
	b := bytes.Repeat([]byte("a"), station.ChunkSize+111)
	name := filepath.Join(t.TempDir(), "input")
	if e := os.WriteFile(name, b, 0600); e != nil {
		t.Fatal(e)
	}
	if e := runPut(c, []string{name, "素材/result.bin"}, true); e != nil {
		t.Fatal(e)
	}
	got, e := os.ReadFile(filepath.Join(base, vmagent.DesktopDir, "素材", "result.bin"))
	if e != nil || !bytes.Equal(got, b) || !dropped.Load() || commits.Load() != 1 || blocks.Load() != 3 {
		t.Fatalf("published=%d dropped=%t commits=%d blocks=%d err=%v", len(got), dropped.Load(), commits.Load(), blocks.Load(), e)
	}
}

func TestTransferPipeRoundTrip(t *testing.T) {
	root := t.TempDir()
	var mu sync.Mutex
	var ops []string
	c := newTransferPipe(t, t.TempDir(), 64<<20, func(req, reply proto.Msg) {
		if req.T == "fixture.folder" {
			var v station.FileSlice
			if req.Decode(&v) == nil && (v.Op == "sum" || v.Op == "commit") {
				mu.Lock()
				ops = append(ops, v.Op)
				mu.Unlock()
			}
		}
	})
	source := filepath.Join(root, "input.dat")
	target := filepath.Join(root, "result.dat")
	chunked := bytes.Repeat([]byte("compressible-"), (station.ChunkSize+200)/13)
	if len(chunked) <= station.ChunkSize {
		t.Fatal("fixture too short")
	}
	if err := os.WriteFile(source, chunked, 0600); err != nil {
		t.Fatal(err)
	}
	if err := runPut(c, []string{source, "素材/"}, false); err != nil {
		t.Fatal(err)
	}
	if err := runPut(c, []string{source, "素材/"}, false); err != nil {
		t.Fatal("duplicate", err)
	}
	if err := runGet(c, []string{"素材/input.dat", target}, false); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(chunked, got) {
		t.Fatal("round trip", len(got), err)
	}
	if _, err = os.Stat(target + partialSuffix); !os.IsNotExist(err) {
		t.Fatal("leftover partial", err)
	}
	if _, err = os.Stat(target + partialSuffix + ".json"); !os.IsNotExist(err) {
		t.Fatal("leftover record", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(ops, []string{"commit", "sum"}) {
		t.Fatalf("events %q", ops)
	}
	t.Logf("round-trip %d bytes, sha256 %x", len(got), sha256.Sum256(got))
}

func TestTransferRecursiveAndMany(t *testing.T) {
	root := t.TempDir()
	c := newTransferPipe(t, t.TempDir(), 64<<20, nil)
	src := filepath.Join(root, "样本")
	dst := filepath.Join(root, "返回")
	for _, dir := range []string{src, filepath.Join(src, "子目录"), filepath.Join(src, "空目录"), dst} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	original := map[string]string{"一.txt": "one", "二.txt": "two", "子目录/图.bin": "image", "子目录/空.txt": ""}
	for name, content := range original {
		if err := os.WriteFile(filepath.Join(src, filepath.FromSlash(name)), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := runPut(c, []string{"-r", src, "./素材/"}, false); err != nil {
		t.Fatal(err)
	}
	if err := runGet(c, []string{"--recursive", "/素材/样本", dst}, false); err != nil {
		t.Fatal(err)
	}
	for name, want := range original {
		got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Fatalf("%q got %q: %v", name, got, err)
		}
	}
	if _, e := os.Lstat(filepath.Join(dst, "空目录")); !os.IsNotExist(e) {
		t.Fatal("empty directory was created")
	}
	keep := filepath.Join(dst, "一.txt")
	if err := os.WriteFile(keep, []byte("local"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runGet(c, []string{"-r", "素材/样本", dst}, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(keep); string(got) != "local" {
		t.Fatal("overwrote retained file")
	}
	if err := runGet(c, []string{"-ryf", "素材/样本", dst}, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(keep); string(got) != "one" {
		t.Fatal("explicit replacement did not occur")
	}
	a, b := filepath.Join(src, "一.txt"), filepath.Join(src, "二.txt")
	if err := runPut(c, []string{a, b, "素材/多份/"}, false); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := runGet(c, []string{"素材/多份/一.txt", "素材/多份/二.txt", dest}, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"一.txt", "二.txt"} {
		data, err := os.ReadFile(filepath.Join(dest, name))
		if err != nil || string(data) != original[name] {
			t.Fatal(fmt.Sprintf("multi %s", name), err)
		}
	}
}

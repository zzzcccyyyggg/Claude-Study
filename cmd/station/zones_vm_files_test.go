package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"
	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
)

func localFileGuest(t *testing.T) (context.Context, *localSlot) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	s, err := openSlotWithVM("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	if err = s.configure(ctx, proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"}); err != nil {
		t.Fatal(err)
	}
	if st := s.gateway.LocalStatus(); !st.VMFilesSupported || st.VMState != "off" || st.VMExecSupported || !st.VMPortSupported || st.VMDesktopOpenSupported {
		t.Fatal(st)
	}
	return ctx, s
}

func requireVMFile(t *testing.T, ctx context.Context, s *localSlot, mode, name string, data []byte, state string, trace ...string) labTask {
	t.Helper()
	job, err := s.vmFiles(ctx, mode, name, data)
	if err != nil || job.Task != mode || job.State != state || job.Status == nil || job.ID != "" || len(trace) > 0 && !slices.Equal(job.Trace, trace) {
		t.Fatalf("%s: state=%s trace=%v err=%v", mode, job.State, job.Trace, err)
	}
	if (job.File != nil) != (mode == "get") {
		t.Fatalf("unexpected file for %s", mode)
	}
	return job
}

func TestLocalVMFilesLifecycle(t *testing.T) {
	ctx, s := localFileGuest(t)
	const guest = "/home/dev/隔离/样本.bin"
	data := []byte{0, 1, 2, 3, 4, 0xff}
	requireVMFile(t, ctx, s, "put", guest, data, "done", "status", "vm.ensure", "put", "vm.files.put", "rm")
	requireVMFile(t, ctx, s, "stop", "", nil, "off", "vm.stop")
	cold := requireVMFile(t, ctx, s, "get", guest, nil, "done", "status", "vm.ensure", "vm.files.get", "get", "rm")
	if cold.File == nil || !bytes.Equal(cold.File.Data, data) {
		t.Fatal("copy changed after power cycle")
	}
	// Do not use or delete a same-named station file owned by someone else.
	const other = "成果/样本.bin"
	unrelated := []byte("other")
	var saved proto.PutReply
	if err := s.call(&labTask{}, "put", proto.PutReq{Path: other, Size: int64(len(unrelated)), Sha256: digestFile(unrelated), Data: unrelated}, &saved); err != nil || !saved.Done {
		t.Fatal(err, saved)
	}
	got := requireVMFile(t, ctx, s, "get", "隔离/样本.bin", nil, "done", "status", "vm.files.get", "get", "rm")
	if got.File.Name != "样本.bin" || !bytes.Equal(got.File.Data, data) {
		t.Fatal("wrong copy")
	}
	var remain proto.GetReply
	if err := s.call(&labTask{}, "get", proto.GetReq{Path: other}, &remain); err != nil || !bytes.Equal(remain.Data, unrelated) {
		t.Fatal("unrelated file changed", err)
	}
	var summary station.DuReply
	if err := s.call(&labTask{}, "du", station.PathReq{Path: "成果"}, &summary); err != nil || summary.Files != 1 || summary.Bytes != int64(len(unrelated)) {
		t.Fatal("station temporary file leaked", summary, err)
	}
	requireVMFile(t, ctx, s, "put", guest, []byte{}, "done")
	if got = requireVMFile(t, ctx, s, "get", guest, nil, "done"); len(got.File.Data) != 0 {
		t.Fatal("guest did not retain empty replacement")
	}
	if job, err := s.vmFiles(ctx, "get", "no-such.bin", nil); err == nil || job.File != nil || !slices.Equal(job.Trace, []string{"status", "vm.files.get"}) {
		t.Fatal("missing file", job.Trace, err)
	}
}

func TestLocalVMFilesBlocks(t *testing.T) {
	ctx, s := localFileGuest(t)
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	data := bytes.Repeat([]byte{3, 0, 9, 1}, station.ChunkSize/4+1)
	put := requireVMFile(t, ctx, s, "put", "大文件.bin", data, "done", "status", "put", "xfer.pc", "xfer.pc", "chunk", "chunk", "commit", "vm.files.put", "rm")
	get := requireVMFile(t, ctx, s, "get", "大文件.bin", nil, "done", "status", "vm.files.get", "get", "xfer.pc", "xfer.pc", "want", "want", "sum", "rm")
	if !bytes.Equal(get.File.Data, data) || put.Status.UsedMB != 0 || get.Status.UsedMB != 0 {
		t.Fatal("bad bytes or station space not reclaimed", put.Status, get.Status)
	}
	for _, root := range []string{"素材", "成果"} {
		var summary station.DuReply
		if err := s.call(&labTask{}, "du", station.PathReq{Path: root}, &summary); err != nil || summary.Files != 0 || summary.Bytes != 0 {
			t.Fatal(root, summary, err)
		}
	}
}

func TestLocalVMFilesGuards(t *testing.T) {
	ctx, s := localFileGuest(t)
	for _, q := range []struct {
		mode, path string
		data       []byte
	}{
		{"get", "/etc/file", nil}, {"get", "../other", nil}, {"get", "/home/dev/../x", nil},
		{"get", "/home/dev/.pc/sync/盖掉之前/secret", nil}, {"put", ".wscompute-replay/slot", nil},
		{"put", "dir\\file", nil}, {"put", "a//b", nil}, {"put", "a/.", nil}, {"put", "a.传输中", nil},
		{"get", "ok.bin", []byte{}}, {"put", "ok.bin", make([]byte, gate.LocalAttachmentLimit+1)},
		{"stop", "unexpected", nil}, {"ensure", "", []byte{}}, {"exec", "", nil}, {"put", "", nil},
	} {
		job, err := s.vmFiles(ctx, q.mode, q.path, q.data)
		if err == nil || len(job.Trace) != 0 || job.File != nil {
			t.Fatal(q.mode, q.path, job.Trace, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if job, err := s.vmFiles(cancelled, "ensure", "", nil); !errors.Is(err, context.Canceled) || len(job.Trace) != 0 {
		t.Fatal(job.Trace, err)
	}
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	s.gateway.State.Policy.Set = []string{"task"}
	if job, err := s.vmFiles(ctx, "put", "ok.bin", []byte("abc")); err == nil || len(job.Trace) != 0 {
		t.Fatal("native revoked", job.Trace, err)
	}
	fixed, err := openLocalSlot()
	if err != nil {
		t.Fatal(err)
	}
	defer fixed.close()
	if job, err := fixed.vmFiles(ctx, "ensure", "", nil); err == nil || len(job.Trace) != 0 {
		t.Fatal("task-only slot", job.Trace, err)
	}
}

func TestLocalVMFilesReceipt(t *testing.T) {
	const guest = "/home/dev/one/file.bin"
	for _, r := range []vmCopyReceipt{
		{Path: "成果/file.bin"}, {Path: "成果/file-ABCDEFGHIJK2.bin", Renamed: true},
	} {
		if !vmResultMatches(guest, r) {
			t.Fatal(r)
		}
	}
	for _, r := range []vmCopyReceipt{
		{Path: "成果/other.bin"}, {Path: "成果/dir/file.bin"}, {Path: "素材/file.bin"},
		{Path: "成果/file.bin", Renamed: true}, {Path: "成果/file-ABCDEFGHIJK2.bin"},
		{Path: "成果/file-ABC.bin", Renamed: true}, {Path: "成果/file-ABCDEFGH1234.bin", Renamed: true},
	} {
		if vmResultMatches(guest, r) {
			t.Fatal(r)
		}
	}
}

// Delay a real forwarded copy at the station boundary. Cancellation may
// race a commit, in which case its station file must still be reclaimed.
func TestLocalVMFilesCancellation(t *testing.T) {
	for _, committed := range []bool{false, true} {
		name := "pending"
		if committed {
			name = "already-committed"
		}
		t.Run(name, func(t *testing.T) {
			s := newSlot()
			s.enableVMFiles()
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			timer := time.AfterFunc(5*time.Second, func() { b.Close() })
			defer timer.Stop()
			attached := make(chan error, 1)
			go func() { attached <- s.gateway.AttachLocal(a) }()
			n, err := proto.Handshake(b, proto.Hello{Role: "station", Min: 1, Max: 1, Caps: s.gateway.State.Caps}, 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			peer := proto.NewSession(b, n, 0, 0)
			defer peer.Close()
			send := func(kind string, id uint64, v any) {
				t.Helper()
				if err := peer.Send(packet(t, kind, id, v)); err != nil {
					t.Fatal(err)
				}
			}
			read := func(kind string) proto.Msg {
				t.Helper()
				m, err := peer.Recv()
				if err != nil || m.T != kind || m.ID == 0 {
					t.Fatal("want", kind, "got", m.T, m.ID, err)
				}
				return m
			}
			send("station.status", 0, proto.StationStatus{Tiers: []string{"task", "native"}, VMState: "running"})
			if err = <-attached; err != nil {
				t.Fatal(err)
			}
			defer s.gateway.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var result labTask
			done := make(chan error, 1)
			go func() {
				var e error
				result, e = s.vmFiles(ctx, "get", "in.bin", nil)
				done <- e
			}()
			start := read("vm.files.get")
			req, err := station.DecodeFileRequest(start.T, start.Body)
			if err != nil || req.Guest != "/home/dev/in.bin" {
				t.Fatal(req, err)
			}
			cancel()
			stop := read("vm.files.cancel")
			stopped, err := station.DecodeFileRequest(stop.T, stop.Body)
			if err != nil || stopped.ID != req.ID || stop.ID == start.ID {
				t.Fatal(stopped, err)
			}
			trace := []string{"status", "vm.files.get", "vm.files.cancel"}
			send("reply", stop.ID, map[string]bool{"found": !committed})
			if committed {
				send("reply", start.ID, station.VMFileResult{Path: "成果/in.bin", Bytes: 4})
				rm := read("rm")
				var q station.PathReq
				if rm.Decode(&q) != nil || q.Path != "成果/in.bin" || q.Recursive {
					t.Fatal(q)
				}
				send("reply", rm.ID, station.RmReply{Removed: 1})
				trace = append(trace, "rm")
			} else {
				send("error", start.ID, proto.ErrorBody{Code: "cancelled"})
			}
			if err = <-done; !errors.Is(err, context.Canceled) || result.File != nil || !slices.Equal(trace, result.Trace) {
				t.Fatal(result.Trace, err)
			}
		})
	}
}

func TestVMFileStartup(t *testing.T) {
	for _, state := range []string{"off", "starting", "configuring", "running", "stopping", "error", "", "unknown"} {
		for _, grant := range []string{"ok", "offline", "paused", "disabled", "task"} {
			st := proto.PcStatus{Online: grant != "offline", Paused: grant == "paused", VMFilesSupported: grant != "disabled", VMState: state, Effective: []string{"native"}}
			if grant == "task" {
				st.Effective = []string{"task"}
			}
			start, err := vmFileStartup(st)
			waiting := state == "off" || state == "starting" || state == "configuring"
			if start != (grant == "ok" && waiting) || (err == nil) != (grant == "ok" && (waiting || state == "running")) {
				t.Fatalf("state %q grant %q start=%v error=%v", state, grant, start, err)
			}
		}
	}
}

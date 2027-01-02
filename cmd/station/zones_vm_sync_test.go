package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

func guestProjectOp(t *testing.T, s *localSlot, req vmproto.ProjectSyncRequest) vmproto.ProjectSyncResult {
	t.Helper()
	var task labTask
	var raw json.RawMessage
	if err := s.call(&task, "sync.project", req, &raw); err != nil || !slices.Equal(task.Trace, []string{"sync.project"}) {
		t.Fatal(req.Op, err, task.Trace)
	}
	var reply vmproto.ProjectSyncResult
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatal(req.Op, err)
	}
	if req.Op == "commit" {
		want, err := json.Marshal(vmproto.ProjectSyncResult{BackupDir: reply.BackupDir})
		if err != nil || !bytes.Equal(raw, want) {
			t.Fatalf("unexpected commit body %s, want %s", raw, want)
		}
	}
	return reply
}

func guestProjectDenied(t *testing.T, s *localSlot, req vmproto.ProjectSyncRequest) {
	t.Helper()
	if err := s.call(&labTask{}, "sync.project", req, &vmproto.ProjectSyncResult{}); err == nil {
		t.Fatal("accepted an invalid guest sync request", req.Op)
	}
}

const (
	zoneSyncProject = "回合-abc123"
	zoneSyncName    = "资料/汇总.txt"
	zoneSyncGuest   = "/home/dev/项目/" + zoneSyncProject + "/" + zoneSyncName
)

func guestProjectCommit(t *testing.T, s *localSlot, id string, data []byte, backup bool) vmproto.ProjectSyncResult {
	t.Helper()
	req := vmproto.ProjectSyncRequest{Op: "begin", Project: zoneSyncProject, ID: id}
	guestProjectOp(t, s, req)
	hash := digestFile(data)
	req.Op = "manifest"
	req.Entries = []vmproto.ProjectSyncEntry{{Kind: "dir", Path: "资料"}, {Kind: "file", Path: zoneSyncName, Size: int64(len(data)), Hash: hash}}
	guestProjectOp(t, s, req)
	req.Op, req.Entries = "plan", nil
	plan := guestProjectOp(t, s, req)
	want := []vmproto.ProjectSyncItem{{Kind: "need", Value: hash}}
	if backup {
		want = append([]vmproto.ProjectSyncItem{{Kind: "backup", Value: zoneSyncName}}, want...)
	}
	if !plan.Done || !slices.Equal(plan.Items, want) {
		t.Fatal("wrong sync plan", plan)
	}
	req.Op, req.Hash = "want", hash
	if n := guestProjectOp(t, s, req).Size; n != int64(len(data)) {
		t.Fatal("incorrect expected length", n)
	}
	req.Op = "blob"
	for offset := 0; offset < len(data); {
		end := min(len(data), offset+vmproto.MaxSyncInline)
		req.Offset, req.Data, req.Final = int64(offset), data[offset:end], end == len(data)
		guestProjectOp(t, s, req)
		offset = end
	}
	result := guestProjectOp(t, s, vmproto.ProjectSyncRequest{Op: "commit", Project: req.Project, ID: id})
	if result.Done || (result.BackupDir != "") != backup {
		t.Fatal("unexpected commit receipt", result)
	}
	return result
}

func TestZoneVMGuestSyncFileRoundTrip(t *testing.T) {
	ctx, s := localFileGuest(t)
	if st := s.gateway.LocalStatus(); !st.VMSyncSupported || !st.StreamSupported || !st.VMFilesSupported || !st.VMToolchainSupported || st.VMExecSupported || !st.VMPortSupported || st.VMDesktopOpenSupported || st.StreamConnected {
		t.Fatal("wrong disposable guest capabilities", st)
	}
	const first = "11111111111111111111111111111111"
	guestProjectDenied(t, s, vmproto.ProjectSyncRequest{Project: zoneSyncProject, ID: first, Op: "begin"})
	requireVMFile(t, ctx, s, "ensure", "", nil, "running", "vm.ensure")
	data := bytes.Repeat([]byte("AB"), vmproto.MaxSyncInline/2+13)
	guestProjectCommit(t, s, first, data, false)
	read := func(want []byte) {
		t.Helper()
		r := requireVMFile(t, ctx, s, "get", zoneSyncGuest, nil, "done")
		if r.File.Name != "汇总.txt" || !bytes.Equal(r.File.Data, want) {
			t.Fatal("vm.files.get saw different bytes from the synced project")
		}
	}
	read(data)
	edit := []byte("客机内的本地修改")
	requireVMFile(t, ctx, s, "put", zoneSyncGuest, edit, "done")
	read(edit)
	requireVMFile(t, ctx, s, "stop", "", nil, "off")
	read(edit)
	const second = "22222222222222222222222222222222"
	latest := []byte("隔离区的更新")
	receipt := guestProjectCommit(t, s, second, latest, true)
	read(latest)
	if !strings.HasPrefix(receipt.BackupDir, "/home/dev/.pc/sync/盖掉之前/") || !strings.HasSuffix(receipt.BackupDir, "-"+second) {
		t.Fatal("unexpected guest backup root", receipt)
	}
	// Only the exact backup path from this transaction is read. The generic
	// workspace path parser remains closed to private .pc directories.
	saved := receipt.BackupDir + "/" + zoneSyncName
	if _, err := vmCopyPath(saved, false); err == nil {
		t.Fatal("private backup path leaked into the generic parser")
	}
	q := station.VMFileRequest{ID: "12345678123456781234567812345678", Guest: saved}
	var copied vmCopyReceipt
	if err := s.requestVMCopy(ctx, &labTask{}, "vm.files.get", q, &copied); err != nil || !vmResultMatches(saved, copied) || copied.Bytes == nil || *copied.Bytes != int64(len(edit)) {
		t.Fatal("failed to recover guest backup", copied, err)
	}
	var file proto.GetReply
	if err := s.call(&labTask{}, "get", proto.GetReq{Path: copied.Path}, &file); err != nil || !bytes.Equal(file.Data, edit) {
		t.Fatal("wrong guest conflict backup", err)
	}
	q.Path = copied.Path
	if err := s.requestVMCopy(ctx, &labTask{}, "vm.files.put", q, &vmCopyReceipt{}); err == nil {
		t.Fatal("guest sync backup accepted a write")
	}
	otherCtx, other := localFileGuest(t)
	if _, err := other.vmFiles(otherCtx, "get", zoneSyncGuest, nil); err == nil {
		t.Fatal("unrelated guest gained access to this project")
	}
}

func TestZoneVMGuestSyncPolicyAndAbort(t *testing.T) {
	ctx, s := localFileGuest(t)
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	req := vmproto.ProjectSyncRequest{Op: "begin", Project: zoneSyncProject, ID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	guestProjectOp(t, s, req)
	if _, err := s.vmFiles(ctx, "stop", "", nil); !errors.Is(err, gate.ErrLocalBusy) {
		t.Fatal("stopped a guest with pending project data", err)
	}
	req.Op = "manifest"
	for _, entry := range []vmproto.ProjectSyncEntry{
		{Kind: "dir", Path: "../outside"},
		{Kind: "dir", Path: "/home/dev/elsewhere"},
		{Kind: "dir", Path: "folder\\outside"},
		{Kind: "link", Path: "alias", Target: "other"},
		{Kind: "dir", Path: ".ssh"},
	} {
		req.Entries = []vmproto.ProjectSyncEntry{entry}
		guestProjectDenied(t, s, req)
	}
	req.Entries = []vmproto.ProjectSyncEntry{{Kind: "dir", Path: "合法目录"}}
	guestProjectOp(t, s, req)
	req.Op, req.Entries = "plan", nil
	guestProjectOp(t, s, req)
	if err := s.gateway.SetLocalVMFileTiers([]string{"task"}); err != nil {
		t.Fatal(err)
	}
	req.Op = "commit"
	guestProjectDenied(t, s, req)
	if err := s.gateway.SetLocalVMFileTiers([]string{"task", "native"}); err != nil {
		t.Fatal(err)
	}
	if s.gateway.LocalStatus().VMState != "off" {
		t.Fatal("grant started the guest")
	}
	guestProjectDenied(t, s, req)
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	guestProjectDenied(t, s, req)
	req.Op = "begin"
	guestProjectOp(t, s, req)
	req.Op = "abort"
	guestProjectOp(t, s, req)
	req.Op = "commit"
	guestProjectDenied(t, s, req)
	requireVMFile(t, ctx, s, "stop", "", nil, "off")
}

func TestZoneVMGuestSyncBlockTransfer(t *testing.T) {
	ctx, s := localFileGuest(t)
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	const guest = "/home/dev/项目/" + zoneSyncProject + "/大文件.txt"
	data := bytes.Repeat([]byte("Q"), int(station.ChunkSize)+23)
	digest := digestFile(data)
	entry := vmproto.ProjectSyncEntry{Path: "大文件.txt", Kind: "file", Size: int64(len(data)), Hash: digest}
	req := vmproto.ProjectSyncRequest{Project: zoneSyncProject, ID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}
	plan := func() vmproto.ProjectSyncResult {
		t.Helper()
		req.Op = "begin"
		guestProjectOp(t, s, req)
		req.Op, req.Entries = "manifest", []vmproto.ProjectSyncEntry{entry}
		guestProjectOp(t, s, req)
		req.Op, req.Entries = "plan", nil
		return guestProjectOp(t, s, req)
	}
	if r := plan(); !r.Done || !slices.Equal(r.Items, []vmproto.ProjectSyncItem{{Kind: "need", Value: digest}}) {
		t.Fatal(r)
	}
	// A running guest with a real pending digest must not expose sync.put
	// through ordinary Replay.Handle without a public control service.
	raw := map[string]any{"id": req.ID, "project": req.Project, "sha256": digest, "size": len(data)}
	if err := s.call(&labTask{}, "sync.put", raw, &map[string]any{}); err == nil || !strings.HasPrefix(err.Error(), "disabled ") {
		t.Fatal("control-less registration escaped its local helper", err)
	}
	denied := func(ctx context.Context, project, id, hash string, expected ...string) {
		t.Helper()
		s.seq++
		trace, err := s.gateway.PutLocalProject(ctx, s.seq, project, id, hash, data)
		if err == nil || !slices.Equal(trace, expected) {
			t.Fatal("invalid project upload", trace, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	denied(cancelled, req.Project, req.ID, digest)
	denied(ctx, req.Project, req.ID, digestFile([]byte("different")))
	denied(ctx, "其他项目", req.ID, digest, "sync.put")
	denied(ctx, req.Project, "dddddddddddddddddddddddddddddddd", digest, "sync.put")
	s.seq++
	trace, err := s.gateway.PutLocalProject(ctx, s.seq, req.Project, req.ID, digest, data)
	expected := []string{"sync.put"}
	for range station.Connections(2) {
		expected = append(expected, "xfer.pc")
	}
	expected = append(expected, "chunk", "chunk", "commit")
	if err != nil || !slices.Equal(trace, expected) {
		t.Fatal("cannot transfer explicitly requested project blocks", trace, err)
	}
	req.Op = "commit"
	if result := guestProjectOp(t, s, req); result.Done || result.BackupDir != "" {
		t.Fatal(result)
	}
	req.ID = "cccccccccccccccccccccccccccccccc"
	if r := plan(); !r.Done || len(r.Items) != 0 {
		t.Fatal("unchanged file requested again", r)
	}
	req.Op = "commit"
	guestProjectOp(t, s, req)
	if r := requireVMFile(t, ctx, s, "get", guest, nil, "done"); !bytes.Equal(r.File.Data, data) {
		t.Fatal("sync.put returned different project bytes")
	}
	if err := s.gateway.SetLocalVMFileTiers([]string{"task"}); err != nil {
		t.Fatal(err)
	}
	denied(ctx, req.Project, req.ID, digest)
}

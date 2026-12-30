package main

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/vmproto"
)

func guestToolReceipt(t *testing.T, s *localSlot, q vmproto.ToolchainRequest, code int) (proto.ActiveJob, string) {
	t.Helper()
	var task labTask
	var job proto.ActiveJob
	state := "done"
	if code != 0 {
		state = "failed"
	}
	if err := s.call(&task, "toolchain", q, &job); err != nil || job.Task != "虚拟机工具链" || job.State != state || len(job.ID) != 29 || !strings.HasPrefix(job.ID, "vm-") {
		t.Fatal(q.Op, job, err)
	}
	var out vmproto.ExecOutput
	err := s.call(&task, "exec.read", vmproto.ExecRead{ID: job.ID}, &out)
	if err != nil || !out.Done || out.Exit == nil || out.Exit.ID != job.ID || out.Exit.Code != code ||
		out.Offset != 0 || out.Next != int64(len(out.Data)) || !strings.HasSuffix(string(out.Data), "\n") ||
		!slices.Equal(task.Trace, []string{"toolchain", "exec.read"}) {
		t.Fatal(job, out, err, task.Trace)
	}
	return job, string(out.Data)
}

func TestZoneVMGuestToolchainVersionMismatch(t *testing.T) {
	ctx, s := localFileGuest(t)
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	pins, err := vmproto.ClientCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var refused []string
	for _, pin := range pins {
		if !slices.Contains([]string{"node@24", "python@3.10", "python@3.13"}, pin.ID) {
			continue
		}
		q := vmproto.ToolchainRequest{Op: "add", Tool: pin.ID, SHA256: pin.SHA256}
		if err := s.call(&labTask{}, "toolchain", q, &proto.ActiveJob{}); err == nil || err.Error() != "bad_request invalid toolchain request" {
			t.Fatal("client-only pin did not reach the older VM catalog", pin.ID, err)
		}
		refused = append(refused, pin.ID)
		q.SHA256 = strings.Repeat("0", 64)
		if err := s.call(&labTask{}, "toolchain", q, &proto.ActiveJob{}); err == nil || !strings.HasPrefix(err.Error(), "bad_request 虚拟机工具链") {
			t.Fatal("client-side checksum was not verified", pin.ID, err)
		}
	}
	if len(refused) != 3 {
		t.Fatal(refused)
	}
}

func TestZoneVMGuestToolchainReceipts(t *testing.T) {
	ctx, s := localFileGuest(t)
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil || len(pins) != 10 {
		t.Fatal(err, len(pins))
	}
	list := func(seeded bool) {
		t.Helper()
		_, got := guestToolReceipt(t, s, vmproto.ToolchainRequest{Op: "list"}, 0)
		var want string
		for _, p := range pins {
			status := "可安装"
			if p.ID == "go@1.26" && seeded {
				status = "已安装"
			}
			want += p.ID + "  " + status + " " + p.Version + "\n"
		}
		if got != want {
			t.Fatalf("wrong guest catalog or unexpected installation\n%s", got)
		}
	}
	list(true)
	check := func(req vmproto.ToolchainRequest, exit int, contains string) {
		t.Helper()
		if _, text := guestToolReceipt(t, s, req, exit); !strings.Contains(text, contains) {
			t.Fatal(req.Op, text)
		}
	}
	check(vmproto.ToolchainRequest{Op: "apt", Packages: []string{"jq"}}, 0, "已存在")
	check(vmproto.ToolchainRequest{Op: "apt", Packages: []string{"jq", "git"}}, 1, "未安装 git")
	check(vmproto.ToolchainRequest{Op: "apt", Packages: []string{"git"}}, 1, "未安装 git")
	i := slices.IndexFunc(pins, func(p vmproto.ToolchainPin) bool { return p.ID == "go@1.26" })
	if i < 0 {
		t.Fatal("missing synthetic Go toolchain pin")
	}
	goPin := pins[i]
	add := vmproto.ToolchainRequest{Op: "add", Tool: goPin.ID, SHA256: goPin.SHA256}
	// The Windows PC sample only ships x86-64 archive hashes.
	if runtime.GOARCH == "amd64" {
		check(add, 0, "已存在")
	}
	rm := vmproto.ToolchainRequest{Op: "rm", Tool: goPin.ID}
	check(rm, 0, "移除离线安装记录")
	requireVMFile(t, ctx, s, "stop", "", nil, "off")
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	list(false)
	check(rm, 1, "没有这个工具链")
	if runtime.GOARCH == "amd64" {
		check(add, 1, "未下载安装")
	}
	list(false)
}

func TestZoneVMGuestToolchainReadGuards(t *testing.T) {
	ctx, s := localFileGuest(t)
	deny := func(slot *localSlot, op string, body any) {
		t.Helper()
		if err := slot.call(&labTask{}, op, body, &map[string]any{}); err == nil {
			t.Fatal("unexpected authorization", op)
		}
	}
	list := vmproto.ToolchainRequest{Op: "list"}
	deny(s, "toolchain", list)
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	job, text := guestToolReceipt(t, s, list, 0)
	q := vmproto.ExecRead{ID: job.ID, Offset: 2, Max: 7, WaitMs: 50}
	var out vmproto.ExecOutput
	if err := s.call(&labTask{}, "exec.read", q, &out); err != nil || out.Offset != 2 || out.Next != 9 || string(out.Data) != text[2:9] || out.Done || out.Exit != nil {
		t.Fatal(out, err)
	}
	var rows struct{ Jobs []proto.ActiveJob }
	if err := s.call(&labTask{}, "jobs", struct{}{}, &rows); err != nil || len(rows.Jobs) != 0 {
		t.Fatal("toolchain IDs leaked in public jobs", rows, err)
	}
	deny(s, "exec", map[string]any{"argv": []string{"fixture"}})
	deny(s, "cancel", map[string]any{"id": job.ID})
	deny(s, "wait", map[string]any{"id": job.ID})
	deny(s, "exec.read", vmproto.ExecRead{ID: job.ID, Offset: -1})
	deny(s, "exec.read", vmproto.ExecRead{ID: strings.TrimPrefix(job.ID, "vm-")})
	deny(s, "exec.read", map[string]any{"id": job.ID, "argv": []string{"fixture"}})
	deny(s, "toolchain", vmproto.ToolchainRequest{Op: "owner-apt-remove", Packages: []string{"jq"}})
	deny(s, "toolchain", vmproto.ToolchainRequest{Op: "apt", Packages: []string{"jq", "jq"}})
	deny(s, "toolchain", map[string]string{"op": "list", "id": job.ID})
	otherCtx, other := localFileGuest(t)
	requireVMFile(t, otherCtx, other, "ensure", "", nil, "running")
	deny(other, "exec.read", q)
	if err := s.gateway.SetLocalVMFileTiers([]string{"task"}); err != nil {
		t.Fatal(err)
	}
	deny(s, "toolchain", list)
	deny(s, "exec.read", q)
}

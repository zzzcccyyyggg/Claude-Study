package main

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// These tests start below the assistant parser. All records cross the
// station's existing control link, including project sync and output paging.
const wireProject = "合成-qa"
const wireName = "记录 甲.txt"

func wireCheckProject(t *testing.T, ctx context.Context, s *localSlot, data []byte) {
	t.Helper()
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	src, err := pcSyncFiles([]labFile{{Name: wireName, Data: data}}, false)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.sendPCProject(ctx, &labTask{}, wireProject, src, false)
	if err != nil || !slices.Equal(result.needs, []string{digestFile(data)}) || result.bytes != int64(len(data)) {
		t.Fatal("single-file sync", result, err)
	}
	if st := s.gateway.LocalStatus(); st.VMExecSupported || st.StreamConnected || !st.VMToolchainSupported || !st.VMPortSupported {
		t.Fatal("fixed worker changed VM permissions", st)
	}
}

func wireCheckStart(t *testing.T, ctx context.Context, s *localSlot, cmd station.NativeCommand) proto.ActiveJob {
	t.Helper()
	var job proto.ActiveJob
	var task labTask
	err := s.nativeRequest(ctx, &task, "exec", cmd, &job)
	if err != nil || !strings.HasPrefix(job.ID, "vm-") || len(job.ID) != 29 || job.State != "running" ||
		job.Task != "虚拟机命令" || !slices.Equal(task.Trace, []string{"exec"}) {
		t.Fatal("start", job, task.Trace, err)
	}
	return job
}

func wireCheckRead(t *testing.T, ctx context.Context, s *localSlot, job proto.ActiveJob, cancelled bool) string {
	t.Helper()
	var b bytes.Buffer
	for range 32 {
		q := vmproto.ExecRead{ID: job.ID, Offset: int64(b.Len()), Max: 11, WaitMs: 1000}
		var out vmproto.ExecOutput
		err := s.nativeRequest(ctx, &labTask{}, "exec.read", q, &out)
		if err != nil || out.Offset != q.Offset || out.Next != q.Offset+int64(len(out.Data)) || len(out.Data) > q.Max ||
			out.Done != (out.Exit != nil) {
			t.Fatal("read page", err, out.Offset, out.Next, out.Done)
		}
		b.Write(out.Data)
		if !out.Done {
			continue
		}
		if out.Exit.ID != job.ID || out.Exit.Cancelled != cancelled || out.Exit.TimedOut || !cancelled && out.Exit.Code != 0 {
			t.Fatal("wrong terminal receipt", out.Exit)
		}
		state := "done"
		if cancelled {
			state = "cancelled"
		}
		var final proto.ActiveJob
		err = s.nativeRequest(ctx, &labTask{}, "wait", station.TaskAction{ID: job.ID}, &final)
		if err != nil || final.ID != job.ID || final.State != state || final.Task != job.Task {
			t.Fatal("station state after final read", err, final)
		}
		return b.String()
	}
	t.Fatal("output did not terminate")
	return ""
}

func wireCheckDenied(t *testing.T, ctx context.Context, s *localSlot, op string, q any) {
	t.Helper()
	if err := s.nativeRequest(ctx, &labTask{}, op, q, &map[string]any{}); err == nil {
		t.Fatal("unexpected fixture authorization", op)
	}
}

func wireCheckHidden(t *testing.T, ctx context.Context, s *localSlot) {
	t.Helper()
	var list struct {
		Jobs []proto.ActiveJob `json:"jobs"`
	}
	if err := s.nativeRequest(ctx, &labTask{}, "jobs", struct{}{}, &list); err != nil || len(list.Jobs) != 0 {
		t.Fatal("VM receipt exposed on the fixed jobs queue", list, err)
	}
}

func TestPCExecWireProject(t *testing.T) {
	ctx, s := localFileGuest(t)
	data := []byte("合成资料🌱\r\nsecond line\n")
	wireCheckProject(t, ctx, s, data)
	hash := wireCheckStart(t, ctx, s, station.NativeCommand{Project: wireProject, Argv: []string{"sha256sum", wireName}})
	count := wireCheckStart(t, ctx, s, station.NativeCommand{Project: wireProject, Argv: []string{"wc", "-c", wireName}, Bg: true})
	if count.ID == hash.ID {
		t.Fatal("duplicate ID")
	}
	if got := wireCheckRead(t, ctx, s, count, false); got != fmt.Sprintf("%d %s\n", len(data), wireName) {
		t.Fatal("byte count", got)
	}
	want := digestFile(data) + "  " + wireName + "\n"
	if got := wireCheckRead(t, ctx, s, hash, false); got != want {
		t.Fatal("digest", got)
	}
	wireCheckHidden(t, ctx, s)
	var out vmproto.ExecOutput
	if err := s.nativeRequest(ctx, &labTask{}, "exec.read", vmproto.ExecRead{ID: hash.ID, Offset: 64}, &out); err != nil || !out.Done ||
		string(out.Data) != want[64:] || out.Exit == nil || out.Exit.ID != hash.ID {
		t.Fatal("read suffix", out, err)
	}
}

func TestPCExecWireIsolation(t *testing.T) {
	ctx, s := localFileGuest(t)
	cmd := station.NativeCommand{Project: wireProject, Argv: []string{"sha256sum", wireName}}
	wireCheckDenied(t, ctx, s, "exec", cmd)
	wireCheckProject(t, ctx, s, []byte("isolated sample"))
	for _, bad := range []station.NativeCommand{
		{Argv: cmd.Argv}, {Project: "无此项目", Argv: cmd.Argv},
		{Project: wireProject, Argv: []string{"wc", "-c", "缺失.txt"}},
		{Project: wireProject, Argv: []string{"sha256sum", wireName, "other.txt"}},
		{Project: wireProject, Argv: []string{"wc", "-l", wireName}},
		{Project: wireProject, Argv: cmd.Argv, Env: []string{"LANG=C"}},
		{Argv: []string{"unrecognized"}},
	} {
		wireCheckDenied(t, ctx, s, "exec", bad)
	}
	for _, bad := range []string{"../" + wireName, "./" + wireName, "sub/" + wireName, "sub\\" + wireName, "/home/dev/项目/" + wireProject + "/" + wireName} {
		wireCheckDenied(t, ctx, s, "exec", station.NativeCommand{Project: wireProject, Argv: []string{"wc", "-c", bad}})
	}
	job := wireCheckStart(t, ctx, s, cmd)
	wireCheckRead(t, ctx, s, job, false)
	otherCtx, other := localFileGuest(t)
	requireVMFile(t, otherCtx, other, "ensure", "", nil, "running")
	denyReceipt := func(ctx context.Context, slot *localSlot) {
		t.Helper()
		wireCheckDenied(t, ctx, slot, "wait", station.TaskAction{ID: job.ID})
		wireCheckDenied(t, ctx, slot, "cancel", station.TaskAction{ID: job.ID})
		wireCheckDenied(t, ctx, slot, "exec.read", vmproto.ExecRead{ID: job.ID})
	}
	denyReceipt(otherCtx, other)
	wireCheckDenied(t, otherCtx, other, "exec", cmd)
	if err := s.gateway.SetLocalVMFileTiers([]string{"task"}); err != nil {
		t.Fatal(err)
	}
	denyReceipt(ctx, s)
	wireCheckDenied(t, ctx, s, "exec", cmd)
	wireCheckHidden(t, ctx, s)
}

func TestPCExecWireCancel(t *testing.T) {
	ctx, s := localFileGuest(t)
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	job := wireCheckStart(t, ctx, s, station.NativeCommand{Argv: []string{"sleep", "30"}, Bg: true})
	wireCheckHidden(t, ctx, s)
	wireCheckDenied(t, ctx, s, "vm.stop", struct{}{})
	var response proto.ActiveJob
	if err := s.nativeRequest(ctx, &labTask{}, "cancel", station.TaskAction{ID: job.ID}, &response); err != nil ||
		response.ID != job.ID || response.State != "cancelling" {
		t.Fatal("cancel", response, err)
	}
	if got := wireCheckRead(t, ctx, s, job, true); got != "" {
		t.Fatal("unexpected output")
	}
	requireVMFile(t, ctx, s, "stop", "", nil, "off")
	wireCheckDenied(t, ctx, s, "exec.read", vmproto.ExecRead{ID: job.ID})
}

func TestPCExecWireReceiptEviction(t *testing.T) {
	ctx, s := localFileGuest(t)
	requireVMFile(t, ctx, s, "ensure", "", nil, "running")
	sleep := wireCheckStart(t, ctx, s, station.NativeCommand{Argv: []string{"sleep", "30"}, Bg: true})
	done := wireCheckStart(t, ctx, s, station.NativeCommand{Argv: []string{"true"}, Bg: true})
	wireCheckRead(t, ctx, s, done, false) // Observe completion without changing the assistant's cached submission.
	recent := wireCheckStart(t, ctx, s, station.NativeCommand{Argv: []string{"true"}})
	wireCheckRead(t, ctx, s, recent, false)
	recent.State = "done"
	// Only the first two candidates should ever need a status probe.
	// Fill the intervening slots without spawning 60 extra workers.
	for _, test := range []string{"all-marked-live", "recent-foreground", "guest-already-pruned"} {
		t.Run(test, func(t *testing.T) {
			s.toolJobs = []pcToolReceipt{{turn: "other", job: sleep}, {turn: "old", job: done}}
			if test == "guest-already-pruned" {
				s.toolJobs[1].job.ID = "vm-" + strings.Repeat("a", 26)
			}
			for len(s.toolJobs) < station.FixedHistory {
				j := proto.ActiveJob{ID: fmt.Sprintf("vm-fixture-%d", len(s.toolJobs)), Task: pcExecTask, State: "running"}
				s.toolJobs = append(s.toolJobs, pcToolReceipt{turn: "older", job: j})
			}
			if test != "all-marked-live" {
				s.toolJobs[len(s.toolJobs)-1] = pcToolReceipt{turn: "recent", job: recent}
			}
			next := pcToolReceipt{turn: "new", job: proto.ActiveJob{ID: "vm-new", Task: pcToolTask, State: "done"}}
			if got := s.rememberPCReceipt(next); *got != next || len(s.toolJobs) != station.FixedHistory ||
				s.toolJobs[0].job != sleep || s.hasPCReceipt("old") || !s.hasPCReceipt("new") {
				t.Fatal("evicted a live check or kept a stale background submission")
			}
			if test != "all-marked-live" {
				r := &s.toolJobs[len(s.toolJobs)-2]
				if r.job != recent {
					t.Fatal("lost the previous foreground receipt")
				}
				out, err := s.collectCheck(ctx, &zoneTurn{id: "recent"}, 1, "pc-tool-wait", r, new(labTask))
				if err != nil || out["job"] != recent.ID || out["state"] != "done" {
					t.Fatal("cannot read the previous foreground receipt", out, err)
				}
			}
		})
	}
}

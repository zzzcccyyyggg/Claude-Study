package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

func TestPCNativeJobSummaries(t *testing.T) {
	stationTestHome(t)
	disk, err := vmagent.OpenDiskProjects(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	history, err := vmagent.NewOutputHistory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	jobs := vmagent.NewLocalJobs(disk, history)
	defer jobs.Close()

	// The default local inventory only reads synthetic receipts. Compare
	// jobs and late cancellation with the actual, separate exit record.
	stationReply := func(op string, body any) proto.Msg {
		t.Helper()
		req, err := vmproto.NewMsg(op, 1, body)
		if err != nil {
			t.Fatal(err)
		}
		r, err := jobs.StationRequest(t.Context(), req, nil)
		if err != nil || r.T != "reply" || r.ID != req.ID {
			t.Fatalf("%s: %s %v", op, r.Body, err)
		}
		return proto.Msg(r)
	}
	var job proto.ActiveJob
	first := stationReply("toolchain", vmproto.ToolchainRequest{Op: "list"})
	if first.Decode(&job) != nil || !validSafeVMJobID(job.ID) || job.Task != "虚拟机工具链" || job.State != "done" {
		t.Fatal(string(first.Body))
	}
	var output vmproto.ExecOutput
	read := stationReply("exec.read", vmproto.ExecRead{ID: job.ID})
	if read.Decode(&output) != nil || !output.Done || output.Exit == nil || output.Exit.ID != job.ID || output.Exit.Code != 0 || len(output.Data) == 0 {
		t.Fatal(string(read.Body))
	}

	command := func(reply proto.Msg, op string, args ...string) string {
		t.Helper()
		f := pcFixture{t: t, replies: []proto.Msg{reply}}
		out, err := capturePCStdout(t, func() error { return f.command(syntheticMulti, args...) })
		if err != nil || len(f.calls) != 1 || f.calls[0]["t"] != op {
			t.Fatal(out, err, f.calls)
		}
		return out
	}
	line := fmt.Sprintf("%s  虚拟机工具链  已完成  退出码 0，用时 %d 毫秒\n", job.ID, output.Exit.DurationMs)
	list := stationReply("jobs", struct{}{})
	if got := command(list, "jobs", "jobs"); got != line {
		t.Fatalf("jobs=%q want=%q", got, line)
	}
	cancel := stationReply("cancel", station.TaskAction{ID: job.ID})
	if got := command(cancel, "cancel", "cancel", job.ID); got != line {
		t.Fatalf("cancel=%q want=%q", got, line)
	}
	for _, args := range [][]string{{"--json", "jobs"}, {"jobs", "--json"}} {
		text := command(list, "jobs", args...)
		var got []map[string]string
		want := []map[string]string{{"id": job.ID, "task": job.Task, "state": job.State}}
		if json.Unmarshal([]byte(text), &got) != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%v got %q", args, text)
		}
	}

	// Fixed values keep timeout and cancellation display independent of
	// host scheduling and avoid launching any process.
	terminal, err := proto.NewMsg("reply", 1, station.JobsReply{Jobs: []station.JobSummary{
		{ActiveJob: proto.ActiveJob{ID: "vm-a", Task: "虚拟机命令", State: "failed"}, Message: "退出码 17，用时 93 毫秒"},
		{ActiveJob: proto.ActiveJob{ID: "vm-b", Task: "虚拟机命令", State: "failed"}, Message: "运行超时，退出码 -1，用时 1200 毫秒"},
		{ActiveJob: proto.ActiveJob{ID: "vm-c", Task: "虚拟机命令", State: "cancelled"}, Message: "已取消，退出码 -1，用时 9 毫秒"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := "vm-a  虚拟机命令  失败  退出码 17，用时 93 毫秒\n" +
		"vm-b  虚拟机命令  失败  运行超时，退出码 -1，用时 1200 毫秒\n" +
		"vm-c  虚拟机命令  已取消  已取消，退出码 -1，用时 9 毫秒\n"
	if got := command(terminal, "jobs", "jobs"); got != want {
		t.Fatalf("terminal jobs=%q want=%q", got, want)
	}
}

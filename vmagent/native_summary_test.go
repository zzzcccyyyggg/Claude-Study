package vmagent

import (
	"fmt"
	"reflect"
	"testing"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

func TestNativeJobExitMessages(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		exit        vmproto.ExecExit
		want        string
	}{
		{"done", "done", vmproto.ExecExit{}, "退出码 0，用时 0 毫秒"},
		{"failed", "failed", vmproto.ExecExit{Code: 13, DurationMs: 2301}, "退出码 13，用时 2301 毫秒"},
		{"timeout", "failed", vmproto.ExecExit{Code: -1, DurationMs: 60000, TimedOut: true}, "运行超时，退出码 -1，用时 60000 毫秒"},
		{"timeoutZero", "failed", vmproto.ExecExit{TimedOut: true}, "运行超时，退出码 0，用时 0 毫秒"},
		{"cancelled", "cancelled", vmproto.ExecExit{Code: -1, DurationMs: 14, Cancelled: true}, "已取消，退出码 -1，用时 14 毫秒"},
		{"cancelFirst", "cancelled", vmproto.ExecExit{DurationMs: 7, TimedOut: true, Cancelled: true}, "已取消，退出码 0，用时 7 毫秒"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := testJobs(t)
			const id = "vm-check"
			row := proto.ActiveJob{ID: id, Task: "虚拟机命令", State: tc.state}
			exit := tc.exit
			exit.ID = id
			exit.Signal = "synthetic-signal"
			exit.TrackedChanges = &vmproto.TrackedChanges{Paths: []string{"project/private.txt"}}
			if err := j.history.Start(id, 32); err != nil {
				t.Fatal(err)
			}
			if err := j.history.Append(id, []byte("private output")); err != nil {
				t.Fatal(err)
			}
			if err := j.history.Finish(exit); err != nil {
				t.Fatal(err)
			}
			j.jobs[id] = &localJob{info: row}
			j.order = append(j.order, id)

			ask := func(kind string) vmproto.Msg {
				t.Helper()
				var body any = station.TaskAction{ID: id}
				if kind == "jobs" {
					body = struct{}{}
				}
				req, err := vmproto.NewMsg(kind, 93, body)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := j.StationRequest(t.Context(), req, nil)
				if err != nil || resp.T != "reply" || resp.ID != req.ID {
					t.Fatalf("%s response=%s err=%v", kind, resp.Body, err)
				}
				return resp
			}
			want := map[string]string{"id": id, "task": row.Task, "state": tc.state, "message": tc.want}
			var list struct{ Jobs []map[string]string }
			if resp := ask("jobs"); resp.Decode(&list) != nil || !reflect.DeepEqual(list.Jobs, []map[string]string{want}) {
				t.Fatalf("jobs=%s want=%v", resp.Body, want)
			}
			for _, op := range []string{"wait", "cancel", "cancel"} {
				var got map[string]string
				if resp := ask(op); resp.Decode(&got) != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("%s=%s want=%v", op, resp.Body, want)
				}
			}
			g := j.AttachGuest()
			defer g.Close()
			var got map[string]string
			if resp := ask("cancel"); resp.Decode(&got) != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("attached cancel=%s want=%v", resp.Body, want)
			}
			if x := guestCall(t, g, "exec.signal", vmproto.ExecSignal{ID: id, Signal: "term"}, ""); x != nil {
				t.Fatalf("raw guest signal exposed %v", x)
			}
			if len(j.List(true)) != 0 || !reflect.DeepEqual(j.List(false), []proto.ActiveJob{row}) {
				t.Fatalf("changed active or recorded state: %v", j.List(false))
			}
			if out, stored := readAll(t, j, id); out != "private output" || !reflect.DeepEqual(stored, exit) {
				t.Fatalf("output was changed: %q %+v", out, stored)
			}
		})
	}
}

func TestNativeJobSummaryScope(t *testing.T) {
	j := testJobs(t)
	for i := 0; i < 65; i++ {
		id := fmt.Sprintf("vm-%02d", i)
		if err := j.history.Start(id, 16); err != nil {
			t.Fatal(err)
		}
		if err := j.history.Finish(vmproto.ExecExit{ID: id, DurationMs: int64(i)}); err != nil {
			t.Fatal(err)
		}
		j.jobs[id] = &localJob{info: proto.ActiveJob{ID: id, Task: "虚拟机命令", State: "done"}}
		j.order = append(j.order, id)
		j.prune()
	}
	if len(j.List(false)) != 64 {
		t.Fatal(j.List(false))
	}
	// Neither an active job nor a synthetic row without a completed output
	// may be given a fabricated zero exit. The recorded row reuses a live ID.
	for _, state := range []string{"running", "cancelling", "failed"} {
		id := "vm-" + state
		if err := j.history.Start(id, 16); err != nil {
			t.Fatal(err)
		}
		job := &localJob{info: proto.ActiveJob{ID: id, Task: "虚拟机命令", State: state}}
		if state != "failed" {
			job.stop = func() {}
		}
		j.jobs[id] = job
		j.order = append(j.order, id)
	}
	saved := proto.ActiveJob{ID: "vm-64", Task: "预置记录", State: "done"}
	req, _ := vmproto.NewMsg("jobs", 1, struct{}{})
	reply, err := j.StationRequest(t.Context(), req, []proto.ActiveJob{saved})
	var list station.JobsReply
	if err != nil || reply.Decode(&list) != nil || len(list.Jobs) != 68 {
		t.Fatal(reply, err)
	}
	for i, row := range list.Jobs {
		switch {
		case i < 3:
			if row.Message != "" || row.ID != "vm-"+row.State {
				t.Fatal(row)
			}
		case i == 67:
			if row != (station.JobSummary{ActiveJob: saved}) {
				t.Fatal(row)
			}
		default:
			n := 67 - i
			if row.ID != fmt.Sprintf("vm-%02d", n) || row.Message != fmt.Sprintf("退出码 0，用时 %d 毫秒", n) {
				t.Fatal(i, row)
			}
		}
	}
	if len(j.List(true)) != 2 {
		t.Fatal(j.List(true))
	}
}

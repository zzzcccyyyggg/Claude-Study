package main

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

func TestDesktopJobListDetails(t *testing.T) {
	d, peer := localDesktop(t)
	d.jobs.Close()
	history, err := vmagent.NewOutputHistory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { history.Close() })
	d.jobs = vmagent.NewLocalJobs(d.projects, history)
	t.Cleanup(d.jobs.Close)
	area, err := vmagent.OpenFileArea(d.projects, -1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { area.Close() })
	folder, err := vmagent.OpenFolderService(area)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { folder.Close() })
	d.fixed = vmagent.NewFixedJobs(folder, 1)
	t.Cleanup(d.fixed.Close)

	check := func(recorded []proto.ActiveJob, want []map[string]string) {
		t.Helper()
		sent := make(chan error, 1)
		go func() { sent <- d.publishJobs(proto.Msg{T: "jobs", ID: 21}, recorded) }()
		m, err := proto.ReadMsg(peer)
		var rows struct{ Jobs []map[string]string }
		if err != nil || m.ID != 21 || m.T != "reply" || m.Decode(&rows) != nil || !reflect.DeepEqual(rows.Jobs, want) {
			t.Fatalf("reply=%s want=%v, err=%v", m.Body, want, err)
		}
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
	}
	check(nil, []map[string]string{})

	// The local catalog query writes only a fixture receipt. Its text stays
	// in the output history, never in the public list.
	req, err := vmproto.NewMsg("toolchain", 1, vmproto.ToolchainRequest{Op: "list"})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := d.jobs.StationRequest(t.Context(), req, nil)
	var native proto.ActiveJob
	if err != nil || reply.T != "reply" || reply.Decode(&native) != nil || native.ID == "" || native.State != "done" {
		t.Fatal(reply, err)
	}
	output, err := history.Read(t.Context(), vmproto.ExecRead{ID: native.ID})
	if err != nil || !output.Done || output.Exit == nil || output.Exit.Code != 0 || len(output.Data) == 0 {
		t.Fatal(output, err)
	}
	run, err := proto.NewMsg("run", 2, station.TaskRequest{Task: "自检"})
	if err != nil {
		t.Fatal(err)
	}
	if m, err := d.fixed.Handle(t.Context(), run); err != nil || m.T != "reply" {
		t.Fatal(m, err)
	}
	deadline := time.After(3 * time.Second)
	for len(d.fixed.List(true)) > 0 {
		select {
		case <-d.fixed.Changes():
		case <-deadline:
			t.Fatal("fixed task did not finish")
		}
	}
	fixed := d.fixed.List(false)
	if len(fixed) != 1 || fixed[0].State != "done" {
		t.Fatal(fixed)
	}
	recorded := []proto.ActiveJob{{ID: "before", Task: "自检", State: "cancelled"}}
	check(recorded, []map[string]string{
		{"id": native.ID, "task": native.Task, "state": native.State,
			"message": fmt.Sprintf("退出码 0，用时 %d 毫秒", output.Exit.DurationMs)},
		{"id": fixed[0].ID, "task": "自检", "state": "done", "message": "离线任务目录读写校验通过"},
		{"id": "before", "task": "自检", "state": "cancelled"},
	})
}

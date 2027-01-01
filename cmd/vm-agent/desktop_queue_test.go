package main

import (
	"math"
	"sync"
	"testing"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// Hold the only worker at the archive name mapping, before it opens an
// input. Cancel it while held. No archive contents or guest tools are needed.
func TestDesktopFixedQueueStatus(t *testing.T) {
	d, peer := localDesktop(t)
	t.Cleanup(d.jobs.Close)
	area, err := vmagent.OpenFileArea(d.projects, -1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { area.Close() })
	f, err := vmagent.OpenFolderService(area)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	entered, hold := make(chan struct{}), make(chan struct{})
	f.ArchivePath = func(name string) string {
		close(entered)
		<-hold
		return name
	}
	d.fixed = vmagent.NewFixedJobs(f, 1)
	t.Cleanup(d.fixed.Close)
	release := sync.OnceFunc(func() { close(hold) })
	t.Cleanup(release)
	var id uint64
	request := func(kind string, body any, state string) string {
		t.Helper()
		id++
		req, err := proto.NewMsg(kind, id, body)
		if err != nil {
			t.Fatal(err)
		}
		m, err := d.fixed.Handle(t.Context(), req)
		var job station.JobInfo
		if err != nil || m.T != "reply" || m.ID != id || m.Decode(&job) != nil || job.ID == "" || job.State != state {
			t.Fatalf("%s: %v %v %+v", kind, m, err, job)
		}
		return job.ID
	}
	first := request("run", station.TaskRequest{Task: "ZIP打包", Args: []string{"素材/样本.txt"}}, "running")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("archive worker did not start")
	}
	second := request("run", station.TaskRequest{Task: "自检"}, "queued")
	background := proto.ActiveJob{ID: "sample", Task: "自检", State: "running"}
	load := &proto.Workload{MaxJobs: 1, CPUPercent: 50, MemoryMB: 2048, Running: []proto.ActiveJob{background}}
	d.initial.Workload = load
	check := func(queue int, state string) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- d.publishLocked("off") }()
		m, err := proto.ReadMsg(peer)
		var st proto.StationStatus
		if err != nil || m.T != "station.status" || m.ID != 0 || m.Decode(&st) != nil {
			t.Fatal(m, err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if st.Queue != queue {
			t.Errorf("queue=%d want=%d, jobs=%+v", st.Queue, queue, d.fixed.List(false))
		}
		if d.initial.Workload == nil {
			if st.Workload != nil {
				t.Error("invented resource limits")
			}
			return
		}
		if st.Workload == nil || st.Workload.MaxJobs != 1 || len(load.Running) != 1 || load.Running[0] != background {
			t.Fatalf("workload changed: %+v %+v", st.Workload, load)
		}
		rows := st.Workload.Running
		if state != "" {
			if len(rows) != 2 || rows[0].ID != first || rows[0].State != state {
				t.Fatalf("active=%+v, want %s plus background", rows, state)
			}
			rows = rows[1:]
		}
		if len(rows) != 1 || rows[0] != background {
			t.Errorf("unexpected background %+v", rows)
		}
	}
	check(1, "running")
	third := request("run", station.TaskRequest{Task: "自检"}, "queued")
	check(2, "running")
	request("cancel", station.TaskAction{ID: third}, "cancelled")
	check(1, "running")
	d.initial.Queue = int(min(int64(math.MaxInt), int64(1<<53)))
	check(d.initial.Queue, "running")
	d.initial.Queue = 2
	check(3, "running")
	check(3, "running")
	d.initial.Workload = nil
	check(3, "")
	d.initial.Workload = load
	request("cancel", station.TaskAction{ID: second}, "cancelled")
	check(2, "running")
	request("cancel", station.TaskAction{ID: first}, "cancelling")
	check(2, "cancelling")
	release()
	deadline := time.After(3 * time.Second)
	for len(d.fixed.List(true)) != 0 {
		select {
		case <-d.fixed.Changes():
		case <-deadline:
			t.Fatal("queue did not drain")
		}
	}
	check(2, "")
	d.initial.Queue = 0
	check(0, "")
}

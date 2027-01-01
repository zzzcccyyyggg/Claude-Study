package main

import (
	"slices"
	"sync"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

func TestStationJobSnapshotHandoff(t *testing.T) {
	// The worker finishes A and starts B as soon as the first list call
	// drops its lock. Neither possible snapshot contains A with no queue.
	a := proto.ActiveJob{ID: "a", Task: "表格查询", State: "running"}
	b := proto.ActiveJob{ID: "b", Task: "ZIP打包", State: "queued"}
	nextA, nextB := a, b
	nextA.State, nextB.State = "done", "running"
	reads := 0
	list := func(active bool) []proto.ActiveJob {
		reads++
		snapshot := []proto.ActiveJob{b, a}
		if reads > 1 {
			snapshot = []proto.ActiveJob{nextB, nextA}
		}
		if active {
			return slices.DeleteFunc(snapshot, func(v proto.ActiveJob) bool { return v.State != "running" && v.State != "cancelling" })
		}
		return snapshot
	}
	queued, live := fixedJobSnapshot(list)
	if queued != 1 || !slices.Equal(live, []proto.ActiveJob{a}) || reads != 1 {
		t.Fatalf("first report mixed queue snapshots: reads=%d queued=%d running=%v", reads, queued, live)
	}
	queued, live = fixedJobSnapshot(list)
	if queued != 0 || !slices.Equal(live, []proto.ActiveJob{nextB}) || reads != 2 {
		t.Fatalf("second report lost handoff: reads=%d queued=%d running=%v", reads, queued, live)
	}
}

func TestStationJobSnapshotRows(t *testing.T) {
	rows := []proto.ActiveJob{
		{ID: "new", State: "queued"},
		{ID: "active", State: "running"},
		{ID: "old", State: "queued"},
		{ID: "stopping", State: "cancelling"},
		{ID: "ok", State: "done"},
		{ID: "gone", State: "cancelled"},
		{ID: "bad", State: "failed"},
	}
	reads := 0
	list := func(active bool) []proto.ActiveJob {
		reads++
		if active {
			t.Fatal("cannot count waiting jobs from a running-only list")
		}
		return rows
	}
	queued, live := fixedJobSnapshot(list)
	if reads != 1 || queued != 2 || !slices.Equal(live, []proto.ActiveJob{rows[1], rows[3]}) {
		t.Fatal(reads, queued, live)
	}
	rows = rows[4:]
	for range 2 {
		queued, live = fixedJobSnapshot(list)
		if queued != 0 || live == nil || len(live) != 0 {
			t.Fatalf("empty running list or queue changed: %d %#v", queued, live)
		}
		rows = nil
	}
}

// Use the real queue's visibility filter. Hold one synthetic archive
// open while another job waits, so cancellation cannot race completion.
func TestStationJobSnapshotVisibleQueue(t *testing.T) {
	f, cleanup, err := openStationFolder(stationToolset{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	entered, release := make(chan struct{}), make(chan struct{})
	start := sync.OnceFunc(func() { close(entered) })
	f.ArchivePath = func(name string) string {
		start()
		<-release
		return name
	}
	jobs := vmagent.NewFixedJobs(f, 1)
	defer jobs.Close()
	defer close(release)
	request := func(id uint64, kind string, body any) station.JobInfo {
		t.Helper()
		out, err := jobs.Handle(t.Context(), packet(t, kind, id, body))
		var job station.JobInfo
		if err != nil || out.ID != id || out.T != "reply" || out.Decode(&job) != nil {
			t.Fatal(kind, err, out)
		}
		return job
	}
	first := request(1, "run", station.TaskRequest{Task: "ZIP打包", Args: []string{"素材/尚未上传.txt"}})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not enter fixed archive")
	}
	second := request(2, "run", station.TaskRequest{Task: "自检"})
	if second.State != "queued" || second.ID == first.ID {
		t.Fatal(first, second)
	}
	check := func(state string) {
		t.Helper()
		queued, live := fixedJobSnapshot(jobs.List)
		want := proto.ActiveJob{ID: first.ID, Task: "ZIP打包", State: state}
		if queued != 1 || !slices.Equal(live, []proto.ActiveJob{want}) {
			t.Fatal(queued, live)
		}
	}
	check("running")
	request(3, "cancel", station.TaskAction{ID: first.ID})
	check("cancelling")
	jobs.SetPermissions(false, false)
	if queued, live := fixedJobSnapshot(jobs.List); queued != 0 || len(live) != 0 {
		t.Fatalf("hidden work included in snapshot: queued=%d live=%v", queued, live)
	}
}

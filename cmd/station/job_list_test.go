package main

import (
	"maps"
	"net"
	"sync"
	"testing"
	"time"

	"wscompute/gate"
	"wscompute/station"
)

// A real offline station and gate share a private memory pipe. The archive
// pauses before it opens its synthetic missing input, then fails normally.
func TestStationJobListDetails(t *testing.T) {
	f, cleanup, err := openStationFolder(stationToolset{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	entered, hold := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	f.ArchivePath = func(name string) string {
		close(entered)
		<-hold
		return name
	}
	a, b := net.Pipe()
	done := make(chan error, 1)
	go func() { defer b.Close(); done <- serve(b, f, nil) }()
	p := gate.PolicyFile{Server: []string{"task"}, Set: []string{"task"}}
	r := gate.Replay{State: gate.Snapshot{Paired: true, Policy: p}}
	defer func() {
		release()
		r.Close()
		a.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("station did not stop")
		}
	}()
	if err := r.AttachLocal(a); err != nil {
		t.Fatal(err)
	}
	var id uint64
	ask := func(kind string, body, dst any) {
		t.Helper()
		id++
		m, err := r.Handle(packet(t, kind, id, body))
		if err != nil || m.T != "reply" || m.ID != id || m.Decode(dst) != nil {
			t.Fatalf("%s %d: %v %s %v", kind, id, err, m.Body, m)
		}
	}
	var job station.JobInfo
	ask("run", station.TaskRequest{Task: "ZIP打包", Args: []string{"素材/不存在.txt"}}, &job)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not enter archive")
	}
	check := func(state, key, value string) {
		t.Helper()
		var got struct{ Jobs []map[string]string }
		ask("jobs", struct{}{}, &got)
		want := map[string]string{"id": job.ID, "task": "ZIP打包", "state": state, key: value}
		if len(got.Jobs) != 1 || !maps.Equal(got.Jobs[0], want) {
			t.Errorf("jobs=%v want=%v", got.Jobs, want)
		}
	}
	check("running", "step", "处理中")
	release()
	for end := time.Now().Add(3 * time.Second); job.State == "running" && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
		var latest station.JobInfo
		ask("wait", station.TaskAction{ID: job.ID}, &latest)
		job = latest
	}
	if job.State != "failed" || job.Message != "找不到输入文件" {
		t.Fatal(job)
	}
	check("failed", "message", job.Message)
}

// A native guest may send a full job object. The station must forward only
// the display fields, never the result object or arbitrary extra data.
func TestStationGuestJobListDetails(t *testing.T) {
	p := newCopyFixture(t, "vm-exec")
	// The station owns fixed jobs. Their notifications may arrive on
	// either side of the corresponding reply.
	receive := func(id uint64, v any) {
		t.Helper()
		for {
			m, err := p.gate.Recv()
			if err != nil {
				t.Fatal(err)
			}
			if m.T == "station.status" && m.ID == 0 {
				continue
			}
			if m.ID != id || m.T != "reply" || m.Decode(v) != nil {
				t.Fatal(m)
			}
			return
		}
	}
	id := uint64(1)
	p.send("run", id, station.TaskRequest{Task: "自检"})
	var local station.JobInfo
	receive(id, &local)
	for end := time.Now().Add(3 * time.Second); local.State == "running" && time.Now().Before(end); {
		time.Sleep(25 * time.Millisecond)
		id++
		p.send("wait", id, station.TaskAction{ID: local.ID})
		local = station.JobInfo{}
		receive(id, &local)
	}
	if local.State != "done" || local.Message == "" {
		t.Fatal(local)
	}
	id++
	p.send("jobs", id, struct{}{})
	m, err := p.control.Recv()
	if err != nil || m.T != "jobs" || m.ID != id {
		t.Fatal(m, err)
	}
	guest := map[string]any{"id": "a", "task": "自检", "state": "running", "step": "处理中", "message": "快好了",
		"script": map[string]string{"stdout": "private"}, "output": map[string]string{"path": "private"}, "data": "private"}
	if err := p.control.Send(packet(t, "reply", id, map[string]any{"jobs": []any{guest}})); err != nil {
		t.Fatal(err)
	}
	var got struct{ Jobs []map[string]string }
	want := map[string]string{"id": "a", "task": "自检", "state": "running", "step": "处理中", "message": "快好了"}
	wantLocal := map[string]string{"id": local.ID, "task": "自检", "state": "done", "message": local.Message}
	receive(id, &got)
	if len(got.Jobs) != 2 || !maps.Equal(got.Jobs[0], want) || !maps.Equal(got.Jobs[1], wantLocal) {
		t.Fatal(got)
	}
}

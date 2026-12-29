package vmagent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wscompute/vmproto"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "-offline-worker" {
		os.Exit(OfflineWorker(os.Args[2], os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}
func testJobs(t *testing.T) *LocalJobs {
	t.Helper()
	d := openTestDisk(t, t.TempDir())
	h, err := NewOutputHistory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	j := NewLocalJobs(d, h)
	t.Cleanup(func() {
		j.Close()
		if err := h.Close(); err != nil {
			t.Error(err)
		}
	})
	return j
}

func readAll(t *testing.T, j *LocalJobs, id string) (string, vmproto.ExecExit) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var b strings.Builder
	var offset int64
	for {
		r, err := j.history.Read(ctx, vmproto.ExecRead{ID: id, WaitMs: 1000, Max: 4, Offset: offset})
		if err != nil || r.Offset != offset || r.Next != offset+int64(len(r.Data)) {
			t.Fatal(r, err)
		}
		b.Write(r.Data)
		if r.Done {
			if r.Exit == nil {
				t.Fatal("no exit")
			}
			return b.String(), *r.Exit
		}
		offset = r.Next
	}
}
func TestWorkerLifecycle(t *testing.T) {
	j := testJobs(t)
	if timeoutFor(vmproto.ExecStart{}) != time.Hour || timeoutFor(vmproto.ExecStart{Bg: true}) != 0 {
		t.Fatal("default timeout")
	}
	q := vmproto.ExecStart{ID: "sample", Argv: []string{"echo", "任务已完成"}}
	if _, err := j.execStart(q); err != nil {
		t.Fatal(err)
	}
	out, exit := readAll(t, j, q.ID)
	if out != "任务已完成\n" || exit.ID != q.ID || exit.Code != 0 || exit.TrackedChanges != nil {
		t.Fatal(out, exit)
	}
	if _, err := j.execStart(q); err == nil {
		t.Fatal("reused job id")
	}
	if _, err := j.execStart(vmproto.ExecStart{ID: "unused", Argv: []string{"not-a-test-worker"}}); err == nil {
		t.Fatal("unexpected command")
	}
	q = vmproto.ExecStart{ID: "deadline", Argv: []string{"sleep", "10"}, TimeoutSec: 1}
	if _, err := j.execStart(q); err != nil {
		t.Fatal(err)
	}
	_, exit = readAll(t, j, q.ID)
	if !exit.TimedOut || exit.Cancelled || exit.Code == 0 {
		t.Fatal(exit)
	}
}
func TestWorkerLimitsCancelAndClose(t *testing.T) {
	j := testJobs(t)
	for _, bg := range []bool{true, false} {
		for n := 0; n <= 4; n++ {
			id := fmt.Sprintf("job-%t-%d", bg, n)
			_, err := j.execStart(vmproto.ExecStart{ID: id, Bg: bg, Argv: []string{"sleep", "25"}})
			if n == 4 {
				var e *vmproto.Error
				if !errors.As(err, &e) || e.Code != "busy" {
					t.Fatal(id, err)
				}
			} else if err != nil {
				t.Fatal(id, err)
			}
		}
	}
	if len(j.List(true)) != 8 {
		t.Fatal(j.List(true))
	}
	sig := vmproto.ExecSignal{ID: "job-true-2", Signal: "term"}
	if job, err := j.execSignal(sig); err != nil || job.State != "cancelling" {
		t.Fatal(job, err)
	}
	_, exit := readAll(t, j, sig.ID)
	if !exit.Cancelled || exit.TimedOut {
		t.Fatal(exit)
	}
	j.Close()
	if len(j.List(true)) != 0 {
		t.Fatal("still running")
	}
	if _, err := j.execStart(vmproto.ExecStart{ID: "late", Argv: []string{"true"}}); err == nil {
		t.Fatal("started on closed service")
	}
}
func TestTrackedProject(t *testing.T) {
	base := t.TempDir()
	d := openTestDisk(t, base)
	dir := "/home/dev/项目/小项目"
	if d.snapshotProject("/home/dev") != nil || d.snapshotProject(dir+"/sub") != nil {
		t.Fatal("non-project")
	}
	f := file("数据", "abc")
	diskStep(t, d, request{Op: "begin"}, false)
	diskStep(t, d, request{Op: "manifest", Entries: []entry{f, file("another", "abc")}}, false)
	diskStep(t, d, request{Op: "plan"}, false)
	diskStep(t, d, request{Op: "blob", Hash: f.Hash, Data: []byte("abc"), Final: true}, false)
	diskStep(t, d, request{Op: "commit"}, false)
	snap := d.snapshotProject(dir)
	if snap.incomplete || len(snap.files) != 2 {
		t.Fatal(snap)
	}
	if out := d.projectChanges(snap); out.Incomplete || len(out.Paths) != 0 {
		t.Fatal(out)
	}
	p := filepath.Join(base, projectDir, "小项目")
	if err := os.WriteFile(filepath.Join(p, "数据"), []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(p, "another")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "extra"), []byte("ignore"), 0600); err != nil {
		t.Fatal(err)
	}
	if out := d.projectChanges(snap); out.Incomplete || strings.Join(out.Paths, ",") != "another,数据" {
		t.Fatal(out)
	}
	if err := os.WriteFile(filepath.Join(base, manifestPath("小项目")), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if out := d.projectChanges(snap); !out.Incomplete || len(out.Paths) != 0 {
		t.Fatal(out)
	}
}
func TestChangeReportLimits(t *testing.T) {
	d := openTestDisk(t, t.TempDir())
	for _, width := range []int{4, 240} {
		s := &trackedProject{project: "project"}
		for n := range 150 {
			s.files = append(s.files, trackedFile{path: fmt.Sprintf("%0*d", width, n), before: projectVersion{size: 1}})
		}
		out := d.projectChanges(s)
		if !out.Incomplete || len(out.Paths) != min(128, (24<<10)/width) {
			t.Fatal(width, len(out.Paths))
		}
	}
}

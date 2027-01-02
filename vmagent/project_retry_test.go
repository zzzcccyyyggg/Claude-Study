package vmagent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"wscompute/vmproto"
)

// A repeated begin is the original acknowledgement. It is not a fresh
// manifest, a renewed lease, or permission to reuse the id on a new guest.
func TestDiskProjectRetryControl(t *testing.T) {
	for _, backend := range []string{"disk", "memory"} {
		t.Run(backend, func(t *testing.T) {
			var mem MemoryProjects
			apply := mem.Apply
			base := t.TempDir()
			if backend == "disk" {
				d := openTestDisk(t, base)
				apply = d.Apply
			}
			const project = "演示"
			first, other := strings.Repeat("1", 32), strings.Repeat("2", 32)
			call := func(q request, code string) result {
				t.Helper()
				if q.Project == "" {
					q.Project = project
				}
				if q.ID == "" {
					q.ID = first
				}
				got, err := apply(q)
				if code == "busy" {
					var e *vmproto.Error
					if !errors.As(err, &e) || e.Code != code || e.Msg != "另一项项目同步正在进行" {
						t.Fatalf("wanted busy: %v", err)
					}
				} else if code == "expired" {
					if !errors.Is(err, ErrExpired) {
						t.Fatalf("wanted expired: %v", err)
					}
				} else if code == "invalid" {
					if err == nil || errors.Is(err, ErrExpired) {
						t.Fatalf("expected validation error: %v", err)
					}
				} else if err != nil {
					t.Fatalf("%s: %v", q.Op, err)
				} else if q.Op == "begin" || q.Op == "abort" {
					if raw, e := json.Marshal(got); e != nil || string(raw) != "{}" {
						t.Fatalf("%s returned %q, %v", q.Op, raw, e)
					}
				}
				return got
			}
			start := request{Op: "begin"}
			abort := request{Op: "abort"}
			call(abort, "")
			call(request{Op: "abort", ID: "short"}, "invalid")
			call(start, "")
			call(start, "")
			f := file("note", "abcdef")
			call(request{Op: "manifest", Entries: []entry{f}}, "")
			call(start, "")
			plan := call(request{Op: "plan"}, "")
			if len(plan.Items) != 1 || plan.Items[0].Value != f.Hash {
				t.Fatalf("repeated begin erased manifest: %+v", plan)
			}
			call(request{Op: "blob", Hash: f.Hash, Data: []byte("abc")}, "")
			call(start, "")
			call(request{Op: "begin", ID: other}, "busy")
			call(request{Op: "begin", Project: "另一项"}, "busy")
			call(request{Op: "begin", Offset: 4}, "invalid")
			call(request{Op: "abort", ID: other}, "expired")
			call(request{Op: "abort", Project: "另一项"}, "expired")
			call(request{Op: "blob", Hash: f.Hash, Offset: 3, Data: []byte("def"), Final: true}, "")
			call(start, "")
			call(request{Op: "commit"}, "")
			call(request{Op: "commit"}, "expired")
			call(abort, "")
			call(start, "")
			call(abort, "")
			call(abort, "")
			call(request{Op: "plan"}, "expired")
			var content []byte
			if backend == "disk" {
				var err error
				content, err = os.ReadFile(filepath.Join(base, projectDir, project, f.Path))
				if err != nil {
					t.Fatal(err)
				}
			} else {
				content, _ = mem.Read(project, f.Path)
			}
			if string(content) != "abcdef" {
				t.Fatalf("lost committed content: %q", content)
			}
		})
	}
}

func TestDiskProjectRetryDeadline(t *testing.T) {
	now := time.Unix(123, 0)
	d := openTestDisk(t, t.TempDir())
	d.now = func() time.Time { return now }
	begin := request{Op: "begin"}
	diskStep(t, d, begin, false)
	now = now.Add(time.Minute)
	diskStep(t, d, request{Op: "manifest", Entries: []entry{file("note", "abc")}}, false)
	active, view, last := d.tx, d.view, now
	if sessionTTL != 15*time.Minute {
		t.Fatal(sessionTTL)
	}
	now = now.Add(15 * time.Minute)
	diskStep(t, d, begin, false)
	if d.tx != active || d.view != view || !d.tx.last.Equal(last) || !d.SyncActive() {
		t.Fatal("repeat changed transaction at exact deadline")
	}
	now = now.Add(time.Nanosecond)
	if d.SyncActive() {
		t.Fatal("late duplicate renewed transaction")
	}
	diskStep(t, d, begin, false)
	if d.tx == active || d.view == view || !d.tx.last.Equal(now) {
		t.Fatal("expired transfer was reused")
	}
	if items := diskStep(t, d, request{Op: "plan"}, false).Items; len(items) != 0 {
		t.Fatalf("expired manifest survived: %+v", items)
	}
	now = now.Add(15*time.Minute + time.Nanosecond)
	diskStep(t, d, request{Op: "abort"}, false)
	if d.tx != nil || d.view != nil {
		t.Fatal("empty abort leaked work")
	}
}

func TestDiskProjectRetryRace(t *testing.T) {
	d := openTestDisk(t, t.TempDir())
	q := request{Op: "begin", ID: strings.Repeat("a", 32), Project: "demo"}
	start := make(chan struct{})
	errs := make(chan error, 16)
	var group sync.WaitGroup
	for i := 0; i < cap(errs); i++ {
		group.Go(func() {
			<-start
			_, err := d.Apply(q)
			errs <- err
		})
	}
	close(start)
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(d.root.Name(), stateDir))
	if err != nil || len(entries) != 1 || entries[0].Name() != "work-"+q.ID {
		t.Fatalf("unexpected transaction stages: %v, %v", entries, err)
	}
}

func TestDiskProjectRetryAfterDetach(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	configure(t, g)
	q := request{Op: "begin", ID: strings.Repeat("a", 32), Project: "demo"}
	send := func(guest *GuestSession, q request, want string) result {
		t.Helper()
		v := guestCall(t, guest, "sync.project", q, want)
		if want != "" {
			return result{}
		}
		return v.(result)
	}
	send(g, q, "")
	next := q
	next.Op, next.Entries = "manifest", []entry{file("note", "abc")}
	send(g, next, "")
	send(g, q, "")
	next = q
	next.Project = "other"
	send(g, next, "busy")
	fresh := j.AttachGuest()
	defer fresh.Close()
	configure(t, fresh)
	next = q
	next.Op = "abort"
	send(fresh, next, "")
	send(fresh, q, "")
	g.Close()
	send(g, q, "setup_required")
	next.Op = "plan"
	if got := send(fresh, next, ""); !got.Done || len(got.Items) != 0 {
		t.Fatalf("a new guest inherited the original manifest: %+v", got)
	}
}

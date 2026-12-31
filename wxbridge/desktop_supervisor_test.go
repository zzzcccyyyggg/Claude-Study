package wxbridge

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestDesktopSupervisorWiresLockLeaseAndGenerations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wechat.lock")
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	s, err := AcquireDesktopSupervisor(path, "wechat", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := AcquireDesktopSupervisor(path, "other", false); !errors.Is(err, ErrDesktopProcessBusy) {
		t.Fatalf("second supervisor error = %v", err)
	}
	first, err := s.Poll(now, false, false)
	if err != nil || !first.Launch || first.Generation != 1 || !s.watch.Running() {
		t.Fatalf("first poll = %#v, err=%v", first, err)
	}
	lease, err := s.Attach(41, now)
	if err != nil || !lease.Running || lease.Generation != first.Generation || lease.PID != 41 {
		t.Fatalf("attach = %#v, err=%v", lease, err)
	}
	if err := s.Close(); !errors.Is(err, ErrDesktopSupervisorRunning) {
		t.Fatalf("close while live = %v", err)
	}
	ended, err := s.ExitFor(now.Add(time.Second), first.Generation, 0, false)
	if err != nil || ended.Phase != "restart" || ended.Generation != first.Generation {
		t.Fatalf("first exit = %#v, err=%v", ended, err)
	}
	second, err := s.Poll(now.Add(6*time.Second), false, false)
	if err != nil || !second.Launch || second.Generation != 2 {
		t.Fatalf("second poll = %#v, err=%v", second, err)
	}
	if _, err := s.Attach(42, now.Add(6*time.Second)); err != nil {
		t.Fatal(err)
	}
	late, err := s.ExitFor(now.Add(7*time.Second), first.Generation, 9, false)
	if err != nil || !late.Ignored || late.Phase != "stale" || late.Generation != first.Generation {
		t.Fatalf("late exit = %#v, err=%v", late, err)
	}
	state, err := s.State(now.Add(7 * time.Second))
	if err != nil || !state.Lease.Running || state.Lease.Generation != 2 || state.Lease.PID != 42 || !s.watch.Running() {
		t.Fatalf("state after late exit = %#v, err=%v", state, err)
	}
	ended, err = s.ExitFor(now.Add(8*time.Second), second.Generation, 3, false)
	if err != nil || ended.Phase != "starting" || ended.Generation != second.Generation {
		t.Fatalf("second exit = %#v, err=%v", ended, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Poll(now.Add(9*time.Second), false, false); !errors.Is(err, ErrDesktopSupervisorClosed) {
		t.Fatalf("poll after close = %v", err)
	}
	again, err := AcquireDesktopSupervisor(path, "again", false)
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	if err := again.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopSupervisorRejectsInvalidLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wechat.lock")
	if _, err := AcquireDesktopSupervisor(path, "bad owner", false); !errors.Is(err, ErrDesktopSupervisorInput) {
		t.Fatalf("invalid owner error = %v", err)
	}
	s, err := AcquireDesktopSupervisor(path, "wechat", false)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	if _, err := s.Attach(41, now); !errors.Is(err, ErrDesktopSupervisorNotLive) {
		t.Fatalf("attach before poll = %v", err)
	}
	if _, err := s.ExitFor(now, 1, 0, false); !errors.Is(err, ErrDesktopSupervisorNotLive) {
		t.Fatalf("exit before attach = %v", err)
	}
	step, err := s.Poll(now, false, false)
	if err != nil || !step.Launch {
		t.Fatalf("poll = %#v, err=%v", step, err)
	}
	if _, err := s.Attach(0, now); !errors.Is(err, ErrDesktopLeaseInput) {
		t.Fatalf("invalid pid error = %v", err)
	}
	if _, err := s.Attach(41, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Attach(42, now); !errors.Is(err, ErrDesktopSupervisorAttached) {
		t.Fatalf("second attach error = %v", err)
	}
	if _, err := s.ExitFor(now.Add(time.Second), step.Generation, 0, false); err != nil {
		t.Fatal(err)
	}
}

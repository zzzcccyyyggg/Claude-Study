package wxbridge

import (
	"errors"
	"testing"
	"time"
)

func TestDesktopLeaseOwnsOneProcessAndGuardsLateExit(t *testing.T) {
	var lease DesktopLease
	firstAt := time.Unix(100, 0)
	first, err := lease.Start("wechat", 41, firstAt)
	if err != nil || !first.Running || first.Generation != 1 || first.PID != 41 {
		t.Fatalf("first start = %+v, %v", first, err)
	}
	if _, err := lease.Start("wechat", 42, firstAt.Add(time.Second)); !errors.Is(err, ErrDesktopLeaseBusy) {
		t.Fatalf("second start error = %v", err)
	}
	ended, ignored, err := lease.Exit("wechat", 1, 7, firstAt.Add(time.Second))
	if err != nil || ignored || ended.Running || ended.LastExit == nil || ended.LastExit.Code != 7 {
		t.Fatalf("first exit = %+v, ignored=%v, err=%v", ended, ignored, err)
	}
	second, err := lease.Start("wechat", 42, firstAt.Add(2*time.Second))
	if err != nil || !second.Running || second.Generation != 2 || second.PID != 42 {
		t.Fatalf("second start = %+v, %v", second, err)
	}
	late, ignored, err := lease.Exit("wechat", 1, 9, firstAt.Add(3*time.Second))
	if err != nil || !ignored || !late.Running || late.Generation != 2 || late.PID != 42 {
		t.Fatalf("late exit = %+v, ignored=%v, err=%v", late, ignored, err)
	}
	if got := lease.State(); !got.Running || got.Generation != 2 || got.LastExit == nil || got.LastExit.Code != 7 {
		t.Fatalf("state changed by late exit: %+v", got)
	}
}

func TestDesktopLeaseRejectsInvalidInputAndOwner(t *testing.T) {
	var lease DesktopLease
	now := time.Unix(100, 0)
	for _, tc := range []struct {
		owner string
		pid   int64
		when  time.Time
	}{
		{"", 1, now},
		{"wechat/1", 1, now},
		{"wechat", 0, now},
		{"wechat", 1, time.Time{}},
	} {
		if _, err := lease.Start(tc.owner, tc.pid, tc.when); !errors.Is(err, ErrDesktopLeaseInput) {
			t.Fatalf("invalid start %+v returned %v", tc, err)
		}
	}
	if _, err := lease.Start("wechat", 9, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := lease.Exit("other", 1, 0, now.Add(time.Second)); !errors.Is(err, ErrDesktopLeaseOwner) {
		t.Fatalf("wrong owner error = %v", err)
	}
}

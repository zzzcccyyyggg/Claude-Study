package pcagent

import (
	"context"
	"testing"
	"time"
)

func TestActivityTimers(t *testing.T) {
	a := new(activity)
	a.touch()
	done := make(chan struct{})
	release := a.hold()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.expire(ctx, 10*time.Millisecond, func() { close(done) })
	select {
	case <-done:
		t.Fatal("expired during use")
	case <-time.After(30 * time.Millisecond):
	}
	release()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("did not expire")
	}
}
func TestCancelledTimer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	new(activity).expire(ctx, time.Hour, func() { t.Fatal("cancelled") })
}

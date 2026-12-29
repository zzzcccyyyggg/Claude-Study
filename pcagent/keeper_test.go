package pcagent

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func TestSlotNamesAndBackoff(t *testing.T) {
	for i, want := range []string{"pc-agent.pid", "pc-agent-2.pid", "pc-agent-3.pid"} {
		if got := PIDName(Slots[i]); got != want {
			t.Fatal(got)
		}
	}
	k := keeper{poll: PollInterval, refused: RefusedInterval, maxWait: MaxRetry}
	failures := 0
	for _, sec := range []int{10, 20, 40, 80, 120, 120, 120, 120, 120, 120} {
		delay, next := k.nextDelay(failures, io.EOF)
		failures = next
		if delay != time.Duration(sec)*time.Second {
			t.Fatal(sec, delay)
		}
	}
	if wait, fail := k.nextDelay(failures, ErrRefused); fail != 0 || wait != time.Minute {
		t.Fatal(fail, wait)
	}
}
func TestIndependentSlotsAndRelease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var mu sync.Mutex
	used := map[string]int{}
	released := 0
	k := keeper{poll: time.Hour, find: func(name string) string { return name },
		lock:    func(s string) (func(), error) { return func() { mu.Lock(); released++; mu.Unlock() }, nil },
		gateUID: func(string) (uint32, error) { return 12, nil }}
	k.serve(ctx, func(ctx context.Context, name string, uid uint32) error {
		if uid != 12 {
			t.Error(uid)
		}
		mu.Lock()
		used[name]++
		if len(used) == 3 {
			cancel()
		}
		mu.Unlock()
		<-ctx.Done()
		return nil
	})
	if len(used) != 3 || released != 3 {
		t.Fatal(used, released)
	}
}
func TestMissingLockedAndDenied(t *testing.T) {
	k := keeper{poll: time.Second, find: func(string) string { return "" }}
	if wait, n := k.step(t.Context(), "missing", 2, nil); n != 0 || wait != time.Second {
		t.Fatal(n, wait)
	}
	k.find = func(string) string { return "x" }
	k.lock = func(string) (func(), error) { return nil, ErrLocked }
	k.step(t.Context(), "busy", 2, nil)
	count := 0
	k.lock = func(string) (func(), error) { return func() { count++ }, nil }
	k.gateUID = func(string) (uint32, error) { return 0, errors.New("mismatch") }
	k.step(t.Context(), "denied", 2, nil)
	if count != 1 {
		t.Fatal("lease not released")
	}
}
func TestActiveConn(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	tracked := activeConn{Conn: a, activity: &activity{}}
	go func() { b.Write([]byte{'x'}); io.ReadFull(b, make([]byte, 1)) }()
	if _, e := tracked.Read(make([]byte, 1)); e != nil || tracked.activity.last.IsZero() {
		t.Fatal(e)
	}
	tracked.activity.last = time.Time{}
	if _, e := tracked.Write([]byte{'y'}); e != nil || tracked.activity.last.IsZero() {
		t.Fatal(e)
	}
}

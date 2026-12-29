package pcagent

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	PollInterval    = 10 * time.Second
	RefusedInterval = 60 * time.Second
	MaxRetry        = 120 * time.Second
	IdleTimeout     = 30 * time.Minute
)

var (
	Slots      = []string{"gate.sock", "gate-2.sock", "gate-3.sock"}
	ErrRefused = errors.New("station refused")
	ErrLocked  = errors.New("already active")
)

func (c activeConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.activity.touch()
	}
	return n, err
}
func (c activeConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.activity.touch()
	}
	return n, err
}
func isSocket(name string) bool {
	info, err := os.Lstat(name)
	return err == nil && info.Mode()&os.ModeSocket != 0
}

func PIDName(socket string) string {
	name := filepath.Base(socket)
	if suffix, ok := strings.CutPrefix(name, "gate-"); ok {
		return "pc-agent-" + strings.TrimSuffix(suffix, ".sock") + ".pid"
	}
	return "pc-agent.pid"
}

type Attempt func(context.Context, string, uint32) error

func (k keeper) nextDelay(failures int, err error) (time.Duration, int) {
	switch {
	case err == nil:
		return k.poll, failures
	case errors.Is(err, ErrRefused):
		return k.refused, 0
	default:
		return min(k.maxWait, k.poll<<min(failures, 8)), failures + 1
	}
}
func (k keeper) step(ctx context.Context, name string, failures int, run Attempt) (time.Duration, int) {
	socket := k.find(name)
	if socket == "" {
		// A missing socket ends the previous discovery epoch.
		return k.poll, 0
	}
	release, err := k.lock(socket)
	if err != nil {
		return k.poll, failures
	}
	defer release()
	uid, err := k.gateUID(socket)
	if err != nil {
		return k.poll, failures
	}
	return k.nextDelay(failures, run(ctx, socket, uid))
}
func (k keeper) slot(ctx context.Context, name string, run Attempt) {
	for failures := 0; ctx.Err() == nil; {
		wait, next := k.step(ctx, name, failures, run)
		failures = next
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func (k keeper) serve(ctx context.Context, run Attempt) {
	var wg sync.WaitGroup
	for _, name := range Slots {
		wg.Add(1)
		go func() { defer wg.Done(); k.slot(ctx, name, run) }()
	}
	wg.Wait()
}

// Keep recreates independent slot discovery and retry scheduling. The caller
// supplies the local ownership check, exclusive lease and local stream lifecycle.
func Keep(ctx context.Context, base string, check func(string) (uint32, error), lock func(string) (func(), error), run Attempt) {
	dir := filepath.Dir(base)
	k := keeper{find: func(name string) string {
		p := filepath.Join(dir, name)
		if isSocket(p) {
			return p
		}
		return ""
	}, gateUID: check, lock: lock, poll: PollInterval, refused: RefusedInterval, maxWait: MaxRetry}
	k.serve(ctx, run)
}

func Track(c net.Conn) net.Conn {
	a := new(activity)
	a.touch()
	return activeConn{Conn: c, activity: a}
}

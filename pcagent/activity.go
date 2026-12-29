package pcagent

import (
	"context"
	"sync"
	"time"
)

func (a *activity) touch() {
	a.mu.Lock()
	a.last = time.Now()
	a.mu.Unlock()
}
func (a *activity) hold() func() {
	a.mu.Lock()
	a.users++
	a.mu.Unlock()
	// Make the release callback safe to call twice in the offline harness.
	return sync.OnceFunc(func() {
		a.mu.Lock()
		a.users--
		a.last = time.Now()
		a.mu.Unlock()
	})
}
func (a *activity) expire(ctx context.Context, idle time.Duration, expired func()) {
	timer := time.NewTimer(idle)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			a.mu.Lock()
			left := idle
			if a.users == 0 {
				left -= time.Since(a.last)
			}
			if left <= 0 {
				expired()
			}
			a.mu.Unlock()
			if left <= 0 {
				return
			}
			timer.Reset(left)
		}
	}
}

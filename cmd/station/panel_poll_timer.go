package main

import (
	"context"
	"time"
)

// The reference ws-fw-compat.timer starts one minute after boot and uses
// OnUnitActiveSec=30s. The local panel's process lifetime stands in for boot.
// Run the first eligible instant, without adding the unit's 5s accuracy slack.
const (
	panelPollFirst  = time.Minute
	panelPollPeriod = 30 * time.Second
)

// startStationPoll runs only for a live panel. Call the returned stop function
// outside p.mu and before closing the zone session. Multiple callers may stop.
func (p *localPanel) startStationPoll(ctx context.Context) func() {
	return p.startStationPollLoop(ctx, p.pollStationAt)
}

func (p *localPanel) startStationPollLoop(parent context.Context, poll func(context.Context, time.Time)) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	timer := time.NewTimer(panelPollFirst)
	go func() {
		defer close(done)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}

			p.mu.Lock()
			if ctx.Err() != nil {
				p.mu.Unlock()
				return
			}
			// Use actual activation after any lock contention, not a stale
			// timestamp from the timer channel or the simulated zone clock.
			at := time.Now()
			if !p.storeFailed {
				poll(ctx, at)
			}
			p.mu.Unlock()

			// A slow round skips elapsed deadlines. Keep the cadence anchored
			// to activation without ever queuing a catch-up call.
			timer.Reset(panelPollPeriod - time.Since(at)%panelPollPeriod)
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

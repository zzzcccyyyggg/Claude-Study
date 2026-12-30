package main

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestPanelPollTimerCadence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		simulated := time.Unix(1700000000, 0)
		p := &localPanel{z: &zoneSession{now: simulated}}
		start := time.Now()
		var rounds []time.Duration
		stop := p.startStationPollLoop(context.Background(), func(ctx context.Context, at time.Time) {
			if p.mu.TryLock() {
				p.mu.Unlock()
				t.Error("poll ran outside the panel lock")
			}
			if ctx.Err() != nil || !at.Equal(time.Now()) {
				t.Error("poll did not receive the activation time and a live context")
			}
			rounds = append(rounds, at.Sub(start))
		})
		defer stop()
		check := func(after time.Duration, want ...time.Duration) {
			t.Helper()
			time.Sleep(after)
			synctest.Wait()
			if !slices.Equal(rounds, want) {
				t.Fatalf("at %v, polls %v, want %v", time.Since(start), rounds, want)
			}
			if !p.z.now.Equal(simulated) {
				t.Fatal("poll advanced simulated time")
			}
		}
		check(60*time.Second - time.Nanosecond)
		check(time.Nanosecond, time.Minute)
		check(30*time.Second-time.Nanosecond, time.Minute)
		check(time.Nanosecond, time.Minute, 90*time.Second)
		p.mu.Lock()
		p.storeFailed = true
		p.mu.Unlock()
		check(time.Minute, time.Minute, 90*time.Second)
		stop()
		check(time.Minute, time.Minute, 90*time.Second)
	})
}

func TestPanelPollTimerSkipsMissedRounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &localPanel{}
		start := time.Now()
		var rounds []time.Duration
		stop := p.startStationPollLoop(context.Background(), func(_ context.Context, at time.Time) {
			rounds = append(rounds, at.Sub(start))
			if len(rounds) == 1 {
				time.Sleep(72 * time.Second)
			} else {
				time.Sleep(8 * time.Second)
			}
		})
		defer stop()
		// The first activation lasts from 60s to 132s. Both the 90s and
		// 120s deadlines pass while it is active. No immediate replay at 132s.
		time.Sleep(149 * time.Second)
		synctest.Wait()
		if !slices.Equal(rounds, []time.Duration{time.Minute}) {
			t.Fatalf("overlap or catch-up: %v", rounds)
		}
		time.Sleep(31 * time.Second)
		synctest.Wait()
		if !slices.Equal(rounds, []time.Duration{time.Minute, 150 * time.Second, 180 * time.Second}) {
			t.Fatalf("cadence drifted with the duration of a round: %v", rounds)
		}
	})
}

func TestPanelPollTimerStopJoins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &localPanel{}
		running := make(chan struct{})
		release := make(chan struct{})
		stopped := make(chan struct{}, 2)
		stop := p.startStationPollLoop(context.Background(), func(ctx context.Context, _ time.Time) {
			close(running)
			<-ctx.Done()
			<-release
		})
		<-running
		for range 2 {
			go func() {
				stop()
				stopped <- struct{}{}
			}()
		}
		synctest.Wait()
		if len(stopped) != 0 {
			t.Error("stop returned before the active round exited")
		}
		close(release)
		<-stopped
		<-stopped
		stop()
		if !p.mu.TryLock() {
			t.Fatal("stop left the panel locked")
		}
		p.mu.Unlock()
	})
}

func TestPanelPollTimerParentCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		p := &localPanel{}
		count := 0
		stop := p.startStationPollLoop(ctx, func(context.Context, time.Time) { count++ })
		time.Sleep(59 * time.Second)
		// Hold the panel across the first deadline. Even if the timer won
		// the select, the cancelled context must be checked after locking.
		p.mu.Lock()
		time.Sleep(time.Second)
		cancel()
		p.mu.Unlock()
		synctest.Wait()
		time.Sleep(2 * time.Minute)
		stop()
		if count != 0 {
			t.Fatalf("got %d activations after cancellation", count)
		}
	})
}

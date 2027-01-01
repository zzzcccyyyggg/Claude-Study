package mux

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

// relayReader is deliberately kept separate from activityReader.  io.Copy
// must see a Reader wrapper so it cannot bypass activity tracking through an
// optional WriterTo method on the underlying stream.
type relayReader struct {
	io.Reader
	activity *relayActivity
	touch    chan<- struct{}
}

func (r *relayReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.activity.mu.Lock()
		r.activity.last = time.Now()
		r.activity.mu.Unlock()
		select {
		case r.touch <- struct{}{}:
		default:
		}
	}
	return n, err
}

// Relay copies both directions between two half-closing streams. The first
// argument is the cancellation context, followed by the two streams and an
// optional idle timeout. A zero timeout disables the idle check.
//
// A clean EOF half-closes only the destination, allowing the reverse direction
// to finish. Any other copy error, cancellation, or idle expiry closes both
// streams so a blocked reverse copy cannot survive the failed direction.
func Relay(ctx context.Context, a, b HalfCloser, idle time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if a == nil || b == nil {
		return errors.New("mux: nil relay stream")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	activity := &relayActivity{last: time.Now()}
	touch := make(chan struct{}, 1)
	type result struct {
		err   error
		clean bool
	}
	results := make(chan result, 2)
	var closeOnce sync.Once
	closeBoth := func() {
		closeOnce.Do(func() {
			_ = a.Close()
			_ = b.Close()
		})
	}
	copyOne := func(dst, src HalfCloser) {
		_, err := io.Copy(dst, &relayReader{Reader: src, activity: activity, touch: touch})
		clean := err == nil || errors.Is(err, io.EOF)
		if clean {
			if e := dst.CloseWrite(); e != nil {
				err = e
				clean = false
			}
		}
		results <- result{err: err, clean: clean}
	}
	go copyOne(b, a)
	go copyOne(a, b)

	var timer *time.Timer
	var timerC <-chan time.Time
	if idle > 0 {
		timer = time.NewTimer(idle)
		timerC = timer.C
		defer timer.Stop()
	}
	resetIdle := func(d time.Duration) {
		if timer == nil {
			return
		}
		if d <= 0 {
			d = time.Nanosecond
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
		timerC = timer.C
	}

	var firstErr error
	completed := 0
	ctxDone := ctx.Done()
	for completed < 2 {
		select {
		case <-ctxDone:
			if firstErr == nil {
				firstErr = ctx.Err()
			}
			closeBoth()
			ctxDone = nil
		case <-touch:
			resetIdle(idle)
		case now := <-timerC:
			activity.mu.Lock()
			last := activity.last
			activity.mu.Unlock()
			if elapsed := now.Sub(last); elapsed < idle {
				resetIdle(idle - elapsed)
				continue
			}
			if firstErr == nil {
				firstErr = context.DeadlineExceeded
			}
			closeBoth()
			timerC = nil
		case r := <-results:
			completed++
			if r.err != nil && firstErr == nil {
				firstErr = r.err
			}
			if !r.clean || r.err != nil {
				closeBoth()
			}
		}
	}
	closeBoth()
	return firstErr
}

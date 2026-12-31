package wxbridge

import "time"

// Watch describes a single desktop's supervisor. Its owner provides an
// advancing clock, a component switch and the diagnostics lock observation.
// The same owner serializes Start, Poll and Complete with the bridge loop.
type Watch struct {
	active, once, live bool
	generation         uint64
	reason             string
	code               int
	next, since        time.Time
}

type WatchStep struct {
	Phase      string `json:"phase"`
	Generation uint64 `json:"generation"`
	Launch     bool   `json:"launch,omitempty"`
	Run        bool   `json:"run,omitempty"`
	Ignored    bool   `json:"ignored,omitempty"`
	WaitMS     int64  `json:"wait_ms"`
	Code       int    `json:"exit_code"`
}

const watchSleep = 5 * time.Second

func (w *Watch) Active() bool     { return w.active }
func (w *Watch) Since() time.Time { return w.since }

// Start models the non-blocking watch.lock. Starting twice leaves both
// the running worker and its wake-up deadline intact.
func (w *Watch) Start(once bool) bool {
	if w.active {
		return false
	}
	*w = Watch{active: true, once: once, generation: w.generation, reason: "starting"}
	return true
}

func (w *Watch) Status(now time.Time) WatchStep {
	p := WatchStep{Phase: w.reason, Generation: w.generation, Code: w.code}
	if !w.active {
		p.Phase = "stopped"
	}
	if w.next.After(now) {
		p.WaitMS = (w.next.Sub(now) + time.Millisecond - 1).Milliseconds()
	}
	return p
}

func (w *Watch) sleep(now time.Time, phase string, delay time.Duration) WatchStep {
	w.next, w.reason = now.Add(delay), phase
	return w.Status(now)
}

func (w *Watch) stop(code int) WatchStep {
	w.active, w.live, w.code, w.next = false, false, code, time.Time{}
	return w.Status(time.Time{})
}

// Poll offers at most one iteration per observation. A late wake-up cannot
// replay a screenshot for the seconds when no screen was observed.
func (w *Watch) Poll(now time.Time, off, held bool) WatchStep {
	if !w.active || now.Before(w.next) {
		return w.Status(now)
	}
	if !w.live {
		if w.reason == "off" && off {
			return w.sleep(now, "off", watchSleep)
		}
		if held {
			return w.sleep(now, "yield", watchSleep)
		}
		if off {
			if w.once {
				return w.stop(0)
			}
			return w.sleep(now, "disabled", watchSleep)
		}
		w.generation++
		w.live, w.since, w.reason = true, now, "running"
		return WatchStep{Phase: w.reason, Generation: w.generation, Launch: true, Run: true}
	}
	return WatchStep{Phase: "running", Generation: w.generation, Run: true}
}

// Running reports a live child, including one sleeping between ticks.
func (w *Watch) Running() bool { return w.live }

// Exit is an observed child termination. Code zero (for example a local
// keyboard interrupt) differs from a successful iteration of a live child.
func (w *Watch) Exit(now time.Time, code int, off bool) WatchStep {
	return w.ExitFor(now, w.generation, code, off)
}

// ExitFor is the generation-aware form of Exit. A worker must pass the
// generation returned by its launch Poll. A late exit from an older worker is
// reported as ignored and cannot stop or reschedule the current worker.
func (w *Watch) ExitFor(now time.Time, generation uint64, code int, off bool) WatchStep {
	if !w.live {
		return w.Status(now)
	}
	if generation == 0 || generation != w.generation {
		return w.ignored(now, generation)
	}
	w.live = false
	if w.once {
		return w.stop(code)
	}
	if code == 3 {
		if off {
			return w.sleep(now, "off", watchSleep)
		}
		return w.sleep(now, "starting", 0)
	}
	return w.sleep(now, "restart", watchSleep)
}

// Complete accounts for the extra one-second sleep following an exception
// handler. An empty roster has its own five-second loop. Exit code 3 waits
// on the switch, other exits always sleep before the next launch.
func (w *Watch) Complete(now time.Time, step CycleStep, empty, off bool) WatchStep {
	return w.CompleteFor(now, w.generation, step, empty, off)
}

// CompleteFor is the generation-aware form of Complete. It protects the
// supervisor when a previous cycle reports after a restart. The stale result
// is observable through Ignored and leaves all watch state unchanged.
func (w *Watch) CompleteFor(now time.Time, generation uint64, step CycleStep, empty, off bool) WatchStep {
	if !w.live {
		return w.Status(now)
	}
	if generation == 0 || generation != w.generation {
		return w.ignored(now, generation)
	}
	if step.ExitCode != 0 {
		return w.ExitFor(now, generation, step.ExitCode, off)
	}
	if empty {
		return w.sleep(now, "idle", watchSleep)
	}
	if step.Result == "error" {
		return w.sleep(now, "backoff", time.Duration(step.WaitMS)*time.Millisecond+time.Second)
	}
	return w.sleep(now, "running", time.Second)
}

func (w *Watch) ignored(now time.Time, generation uint64) WatchStep {
	step := w.Status(now)
	step.Phase = "stale"
	step.Generation = generation
	step.Ignored = true
	return step
}

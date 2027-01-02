package wxbridge

import "time"

// CycleInput is one synthetic set of observations. Waiting and Changed
// describe the batch pre-check, before any eligible batch is flushed.
type CycleInput struct {
	Off           bool   `json:"off,omitempty"`
	Yield         bool   `json:"yield,omitempty"`
	Manual        bool   `json:"manual,omitempty"`
	Blocked       bool   `json:"blocked,omitempty"`
	Restored      bool   `json:"restored,omitempty"`
	ConfigChanged bool   `json:"config_changed,omitempty"`
	Waiting       bool   `json:"waiting,omitempty"`
	Changed       bool   `json:"changed,omitempty"`
	SnapshotError bool   `json:"snapshot_error,omitempty"`
	Moved         bool   `json:"moved,omitempty"`
	Window        string `json:"window,omitempty"`
}

// Changed compares the new screen to the stored one. Moving describes
// a further change between the first and second samples, 500 ms apart.
type CycleScreen struct {
	Idle      bool `json:"idle,omitempty"`
	Changed   bool `json:"changed,omitempty"`
	Moving    bool `json:"moving,omitempty"`
	Unknown   bool `json:"unknown,omitempty"`
	Corrected bool `json:"corrected,omitempty"`
}

// CycleStep is cumulative within one iteration. Actions are suggestions
// for the owner, not effects: no screen, clock, files or services are used.
type CycleStep struct {
	State       string    `json:"state"`
	Result      string    `json:"result"`
	ExitCode    int       `json:"exit_code,omitempty"`
	Errors      int       `json:"errors,omitempty"`
	Writes      int       `json:"writes,omitempty"`
	Done        bool      `json:"done"`
	Prepared    bool      `json:"prepared,omitempty"`
	Recheck     bool      `json:"recheck,omitempty"`
	ConfigCheck bool      `json:"config_check,omitempty"`
	FlushBefore bool      `json:"flush_before,omitempty"`
	HoldBefore  bool      `json:"hold_before,omitempty"`
	Select      bool      `json:"select,omitempty"`
	Read        bool      `json:"read,omitempty"`
	Stale       bool      `json:"stale,omitempty"`
	FlushAfter  bool      `json:"flush_after,omitempty"`
	HoldAfter   bool      `json:"hold_after,omitempty"`
	Drain       bool      `json:"drain,omitempty"`
	Housekeep   bool      `json:"housekeep,omitempty"`
	WriteStatus bool      `json:"write_status,omitempty"`
	ForceFlush  bool      `json:"force_flush,omitempty"`
	SeenAt      time.Time `json:"seen_at,omitzero"`
	WaitMS      int64     `json:"wait_ms,omitempty"`
	SettleMS    int64     `json:"settle_ms,omitempty"`
}

// A simulated clock can legitimately start at the zero Go time.
type cycleTime struct {
	at  time.Time
	set bool
}

func (t *cycleTime) stamp(now time.Time) {
	t.at, t.set = now, true
}

// Cycle belongs to one event loop. Its zero value starts on the first
// Begin call. The owning loop serializes all transitions.
type Cycle struct {
	state                                    string
	step                                     CycleStep
	origin, now                              time.Time
	checked, configChecked, prepared, status cycleTime
	holdUntil, switched, read, changed       cycleTime
	mouseKnown, snapshot, observed           bool
	legacyClock                              bool
	errors                                   int
}

func (c *Cycle) Reset() { *c = Cycle{} }

// SetLegacyClock restores the integer-duration rules for a recorded tick.
func (c *Cycle) SetLegacyClock(legacy bool) { c.legacyClock = legacy }

func (c *Cycle) Start(now time.Time) {
	origin := c.origin
	if c.state == "" || now.Before(origin) {
		origin = now
	}
	*c = Cycle{state: "starting", origin: origin, now: now, legacyClock: c.legacyClock}
	c.checked.stamp(now)
	c.configChecked.stamp(now)
}

// ElapsedSeconds mirrors the bridge's monotonic clock: round each reading
// to binary64 seconds before subtracting. For example, 90.999 - 60.999 is
// just below 30. Reload resets the timers but keeps the same clock origin.
func (c *Cycle) ElapsedSeconds(now, since time.Time) float64 {
	if c.legacyClock {
		return now.Sub(since).Seconds()
	}
	seconds := func(at time.Time) float64 {
		return float64(at.Sub(c.origin)) / float64(time.Second)
	}
	return seconds(now) - seconds(since)
}

func (c *Cycle) due(t cycleTime, now time.Time, interval time.Duration) bool {
	if c.legacyClock {
		return !t.set || now.Sub(t.at) >= interval
	}
	return !t.set || c.ElapsedSeconds(now, t.at) >= interval.Seconds()
}

func (c *Cycle) State() string {
	if c.state == "" {
		return "starting"
	}
	return c.state
}

func (c *Cycle) HasSnapshot() bool { return c.snapshot }

// RecheckDue lets the owner defer computing a new connection until Begin
// can consume the observation. Only Begin advances the probe timer.
func (c *Cycle) RecheckDue(now time.Time) bool { return c.due(c.checked, now, 30*time.Second) }

// pollConfig is shared with the control-only watcher. Advance the deadline
// even when the current contacts text still matches the launch snapshot.
func (c *Cycle) pollConfig(now time.Time) bool {
	if !c.due(c.configChecked, now, 30*time.Second) {
		return false
	}
	c.configChecked.stamp(now)
	return true
}

func (c *Cycle) healthy() bool {
	return c.state == "running" || c.state == "paused" || c.state == "not-ready"
}

// Unsettled applies only to the pre-flush. An unavailable sample does not
// postpone a batch when there is already a baseline for this chat.
func (c *Cycle) Unsettled(waiting, changed, snapshotError bool) bool {
	return c.healthy() && waiting && (!c.snapshot || changed && !snapshotError)
}

func (c *Cycle) write(now time.Time, force bool) {
	if force || c.due(c.status, now, 10*time.Second) {
		c.status.stamp(now)
		c.step.WriteStatus = true
		c.step.Writes++
	}
}

func (c *Cycle) set(state string) {
	if state != c.state {
		c.state = state
		c.step.State = state
		c.write(c.now, true)
	}
}

func (c *Cycle) end(now time.Time, result string, code int) CycleStep {
	if code != 0 {
		c.step.ForceFlush = true
		c.write(now, true)
	} else if result != "error" {
		c.write(now, false)
	}
	if result != "error" && result != "crashed" {
		c.errors = 0
	}
	c.step.Done, c.step.Result, c.step.ExitCode, c.step.Errors = true, result, code, c.errors
	return c.step
}

// Begin applies control priority, the first flush, due probes, preparation
// and the operator hold. A Done result must not enter Observe.
func (c *Cycle) Begin(now time.Time, in CycleInput) CycleStep {
	if c.state == "" {
		c.Start(now)
	}
	c.now, c.observed = now, false
	c.step = CycleStep{State: c.state}
	if in.Off {
		c.set("off")
		return c.end(now, "off", 3)
	}
	if in.Yield {
		c.set("diag")
		return c.end(now, "yield", YieldCode)
	}
	c.step.FlushBefore = true
	c.step.HoldBefore = c.Unsettled(in.Waiting, in.Changed, in.SnapshotError)
	if in.Blocked && c.RecheckDue(now) {
		c.checked.stamp(now)
		c.step.Recheck = true
		if in.Restored {
			return c.end(now, "reload", 4)
		}
	}
	if c.pollConfig(now) {
		c.step.ConfigCheck = true
		if in.ConfigChanged {
			return c.end(now, "reload", 4)
		}
	}
	failing := !c.healthy()
	every := 30 * time.Second
	if failing {
		every = 10 * time.Second
	}
	if c.due(c.prepared, now, every) {
		c.step.Prepared = true
		c.prepared.stamp(now)
		if in.Window != "" && in.Window != "ok" {
			reason := in.Window
			switch reason {
			case "no-window", "logged-out", "needs-calibration", "wrong-chat":
			default:
				reason = "no-window"
			}
			c.snapshot = false
			c.set(reason)
			return c.end(now, c.state, 0)
		}
		if failing {
			c.snapshot = false
		}
	} else if failing {
		return c.end(now, c.state, 0)
	}
	switch {
	case in.Manual:
		c.set("paused")
	case in.Blocked:
		c.set("not-ready")
	default:
		c.set("running")
	}
	if c.mouseKnown && in.Moved {
		c.holdUntil.stamp(now.Add(3 * time.Second))
	}
	c.mouseKnown = true
	if c.holdUntil.set && now.Before(c.holdUntil.at) {
		return c.end(now, "hold", 0)
	}
	c.step.Select = !in.Manual && c.due(c.switched, now, 15*time.Second)
	return c.step
}

// Observe is used only when a selector has not already handled this round.
// The first change time survives motion and the next stable sample.
func (c *Cycle) Observe(s CycleScreen) CycleStep {
	if c.state == "" || c.step.Done || c.observed {
		return c.step
	}
	c.observed = true
	c.step.Stale = s.Idle && c.read.set && c.due(c.read, c.now, time.Minute)
	if !c.snapshot || c.step.Stale || s.Changed {
		if !c.changed.set {
			c.changed.stamp(c.now)
		}
		c.step.SettleMS = 500
		c.snapshot = !s.Moving
		if c.snapshot {
			c.read.stamp(c.now)
			switch {
			case !s.Unknown:
				c.step.Read = true
				c.step.SeenAt = c.changed.at
				if c.step.SeenAt.Equal(time.Unix(0, 0)) {
					c.step.SeenAt = c.now
				}
				c.changed.set, c.switched.set = false, false
			case c.state == "paused":
				// A manually selected unrelated chat remains untouched.
			case s.Corrected:
				c.snapshot = false
			default:
				c.prepared.stamp(c.now)
				c.set("wrong-chat")
				return c.end(c.now, c.state, 0)
			}
		}
	}
	c.step.FlushAfter, c.step.HoldAfter = true, !c.snapshot
	c.step.Drain = c.state != "paused"
	c.step.Housekeep = true
	return c.step
}

// Finish is idempotent. A successful selection can go directly from
// Begin to Finish, bypassing the second flush and delivery phases.
func (c *Cycle) Finish(now time.Time) CycleStep {
	if c.step.Done || c.state == "" {
		return c.step
	}
	return c.end(now, c.state, 0)
}

// Primed invalidates the old baseline without starting a read-first hold.
func (c *Cycle) Primed() {
	c.snapshot = false
	if !c.step.Done && c.step.FlushAfter {
		c.step.HoldAfter = true
	}
}

func (c *Cycle) Switched(now time.Time) {
	c.Primed()
	c.switched.stamp(now)
}

// Refreshed commits a successful post-send observation. It need not
// reprocess incoming bubbles or transfer the previous change timestamp.
func (c *Cycle) Refreshed(now time.Time) {
	c.snapshot = true
	c.read.stamp(now)
}

// Failed returns the original backoff as data. The host advances its own
// synthetic clock. A forced status write follows the delay except on exit,
// where finalization itself supplies the forced write.
func (c *Cycle) Failed(now time.Time) CycleStep {
	if c.state == "" {
		c.Start(now)
	}
	if c.step.Done {
		c.step = CycleStep{}
	}
	c.step.State = c.state
	c.errors++
	c.snapshot, c.prepared.set = false, false
	if c.errors >= 30 {
		return c.end(now, "crashed", 1)
	}
	waits := [...]int64{1, 2, 5, 10, 30, 60}
	delay := waits[min(c.errors-1, len(waits)-1)]
	c.step.WaitMS = delay * 1000
	c.write(now.Add(time.Duration(delay)*time.Second), true)
	return c.end(now, "error", 0)
}

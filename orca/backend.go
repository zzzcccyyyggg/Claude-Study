package orca

import (
	"encoding/json"
	"strings"
	"time"
)

// Backend consumes observations from one serialized event loop. It never
// launches programs, approves prompts, or connects to a live shell.
type Backend struct{ bindings map[string]*terminalBinding }
type terminalBinding struct {
	handle           string
	created, lastTry time.Time
}
type Turn struct {
	receipt              Receipt
	mode, phase, handle  string
	baseline             []string
	submitted, notBefore time.Time
	previous             map[string]bool
}
type Frame struct {
	Kind     string          `json:"kind"`
	Mode     string          `json:"mode,omitempty"`
	Handle   string          `json:"handle,omitempty"`
	Retry    string          `json:"retry,omitempty"`
	Envelope json.RawMessage `json:"envelope,omitempty"`
}
type Transition struct {
	Next   string `json:"next"`
	Handle string `json:"handle,omitempty"`
	Reason string `json:"reason,omitempty"`
	Retry  string `json:"retry,omitempty"`
	Signal string `json:"signal,omitempty"`
	Delay  int    `json:"delay,omitempty"`
}

func (b *Backend) Forget(session string) { delete(b.bindings, session) }
func (t *Turn) next(phase string) Transition {
	t.phase = phase
	v := Transition{Next: phase}
	switch phase {
	case "before", "idle", "send", "wait", "after", "probe":
		v.Handle = t.handle
	}
	return v
}
func (t *Turn) fail(q *Bridge, now time.Time, reason, retry string) (Transition, error) {
	id := t.receipt.ID
	if e := q.Fail(id, reason, retry); e != nil {
		return Transition{}, e
	}
	p, ok := q.Progress(id)
	if !ok {
		t.baseline = nil
		v := t.next("failed")
		v.Reason = reason
		return v, nil
	}
	phase := "open"
	if p.Phase == "sent" {
		phase = "wait"
	}
	t.notBefore = p.Next
	v := t.next(phase)
	v.Delay = max(0, int(p.Next.Sub(now)/time.Second))
	v.Retry, v.Reason = p.RetryID, reason
	return v, nil
}
func (b *Backend) accept(t *Turn, state *terminalBinding, handle string, now time.Time, created bool) (Transition, error) {
	if !terminalID.MatchString(handle) {
		return Transition{}, ErrInvalid
	}
	for key, other := range b.bindings {
		if other.handle == handle && key != t.receipt.Session {
			return Transition{}, ErrConflict
		}
	}
	t.handle = handle
	state.handle = handle
	if created {
		state.created = now
	}
	t.previous = nil
	return t.next("before"), nil
}
func (b *Backend) listed(t *Turn, q *Bridge, now time.Time, state *terminalBinding, items []Terminal, retry string) (Transition, error) {
	live := map[string]bool{}
	matches := []string{}
	for _, item := range items {
		if !item.Connected {
			continue
		}
		live[item.Handle] = true
		if t.mode == "attach" {
			if strings.Contains(strings.ToLower(item.Title), strings.ToLower(t.receipt.Sender)) {
				matches = append(matches, item.Handle)
			}
		} else if item.Title == t.receipt.Sender && !t.previous[item.Handle] {
			matches = append(matches, item.Handle)
		}
	}
	if t.phase == "relist" {
		if len(matches) != 1 {
			return t.fail(q, now, "launch-failed", "")
		}
		return b.accept(t, state, matches[0], now, true)
	}
	if retry != "" {
		if t.handle == "" || state.handle != t.handle || !live[t.handle] {
			return t.fail(q, now, "no-terminal", "")
		}
		return t.next("before"), nil
	}
	if t.mode == "own" && live[state.handle] {
		return b.accept(t, state, state.handle, now, false)
	}
	if len(matches) == 1 {
		return b.accept(t, state, matches[0], now, false)
	}
	if len(matches) > 1 || t.mode == "attach" {
		return t.fail(q, now, "no-terminal", "")
	}
	if !state.lastTry.IsZero() && now.Sub(state.lastTry) < 10*time.Minute {
		return t.fail(q, now, "launch-failed", "")
	}
	state.lastTry = now
	t.previous = live
	return t.next("create"), nil
}

func (b *Backend) start(q *Bridge, id string, t *Turn, p Progress, f Frame) (Transition, error) {
	if t.phase != "" && t.phase != "open" || len(f.Envelope) > 0 || f.Handle != "" || f.Retry != p.RetryID {
		return Transition{}, ErrConflict
	}
	mode := f.Mode
	if mode == "" {
		mode = t.mode
	}
	if mode == "" {
		mode = "own"
	}
	if mode != "own" && mode != "attach" || t.mode != "" && mode != t.mode {
		return Transition{}, ErrInvalid
	}
	var r Receipt
	for _, item := range q.Pending() {
		if item.ID == id {
			r = item
			break
		}
	}
	if r.Position != 1 || t.receipt.ID != "" && t.receipt.ID != id {
		return Transition{}, ErrNotReady
	}
	if p.Phase == "queued" {
		if !q.Begin(id) {
			return Transition{}, ErrNotReady
		}
	} else if p.Phase != "sending" || p.RetryID == "" {
		return Transition{}, ErrNotReady
	}
	if b.bindings == nil {
		b.bindings = map[string]*terminalBinding{}
	}
	if b.bindings[r.Session] == nil {
		b.bindings[r.Session] = &terminalBinding{}
	}
	t.receipt, t.mode = r, mode
	return t.next("list"), nil
}

// Step binds each reply to the expected phase, queue head and terminal.
// The caller owns the clock and must recheck workspace access on each step.
func (b *Backend) Step(q *Bridge, now time.Time, id string, t *Turn, f Frame) (Transition, error) {
	p, ok := q.Progress(id)
	if !ok || t == nil || now.Before(t.notBefore) || now.Before(p.Next) {
		return Transition{}, ErrNotReady
	}
	if f.Kind == "open" {
		return b.start(q, id, t, p, f)
	}
	state := b.bindings[t.receipt.Session]
	if state == nil || t.receipt.ID != id || f.Kind != t.phase || f.Mode != "" || len(f.Envelope) == 0 {
		return Transition{}, ErrConflict
	}
	if f.Kind == "send" {
		if f.Retry != p.RetryID {
			return Transition{}, ErrConflict
		}
	} else if f.Retry != "" {
		return Transition{}, ErrInvalid
	}
	kind := f.Kind
	switch kind {
	case "relist":
		kind = "list"
	case "before", "after", "probe":
		kind = "read"
	case "idle":
		kind = "wait"
	}
	if kind == "read" || kind == "wait" || kind == "send" {
		if f.Handle != t.handle || state.handle != t.handle || f.Handle == "" {
			return Transition{}, ErrConflict
		}
	} else if f.Handle != "" {
		return Transition{}, ErrInvalid
	}
	v := DecodeEnvelope(kind, f.Envelope)
	if v.Handle != "" && kind == "read" && v.Handle != t.handle {
		return Transition{}, ErrConflict
	}
	if v.Why != "" {
		if f.Kind == "wait" && v.Why == "unreachable" {
			return t.next("probe"), nil
		}
		if f.Kind == "probe" {
			return t.fail(q, now, "unreachable", "")
		}
		if f.Kind == "create" && v.Why != "unreachable" || f.Kind == "relist" {
			return t.fail(q, now, "launch-failed", "")
		}
		if v.Why == "no-terminal" {
			state.handle = ""
		}
		return t.fail(q, now, v.Why, v.Retry)
	}
	switch f.Kind {
	case "list", "relist":
		return b.listed(t, q, now, state, v.Terminals, p.RetryID)
	case "create":
		if v.Handle == "" {
			return t.next("relist"), nil
		}
		return b.accept(t, state, v.Handle, now, true)
	case "before":
		if p.RetryID == "" && !ScreenLooksLikeAgent(t.receipt.Agent, v.Lines) {
			if ScreenAsksHuman(v.Lines) {
				return t.fail(q, now, "blocked", "")
			}
			if !state.created.IsZero() && now.Sub(state.created) < 90*time.Second {
				t.notBefore = now.Add(2 * time.Second)
				next := t.next("before")
				next.Delay = 2
				return next, nil
			}
			return t.fail(q, now, "not-agent", "")
		}
		t.baseline = v.Lines
		if p.RetryID != "" {
			next := t.next("send")
			next.Retry = p.RetryID
			return next, nil
		}
		return t.next("idle"), nil
	case "idle":
		if v.Exited {
			return t.fail(q, now, "no-terminal", "")
		}
		if !v.Idle {
			return t.fail(q, now, "busy", "")
		}
		return t.next("send"), nil
	case "send":
		if p.RetryID != "" && v.RequestID != "" && v.RequestID != p.RetryID {
			return Transition{}, ErrConflict
		}
		if e := q.Confirm(id, p.RetryID); e != nil {
			return Transition{}, e
		}
		t.submitted = now
		next := t.next("wait")
		next.Signal = "delivered"
		if v.Started {
			next.Signal = "started"
		}
		return next, nil
	case "wait", "probe":
		if v.Exited {
			return t.fail(q, now, "no-terminal", "")
		}
		if v.Idle {
			return t.next("after"), nil
		}
		return t.waiting(q, now, v.Blocked)
	case "after":
		if ScreenAsksHuman(v.Lines) {
			return t.waiting(q, now, "agent-interactive-prompt")
		}
		text, ready := CollectScreen(t.baseline, v.Lines, t.receipt.Text, t.receipt.Agent, now.Sub(t.submitted))
		if !ready {
			t.notBefore = now.Add(3 * time.Second)
			next := t.next("wait")
			next.Delay = 3
			return next, nil
		}
		if e := q.Complete(id, text); e != nil {
			return Transition{}, e
		}
		t.baseline = nil
		return t.next("completed"), nil
	}
	return Transition{}, ErrInvalid
}

func (t *Turn) waiting(q *Bridge, now time.Time, blocked string) (Transition, error) {
	notice, e := q.Waiting(t.receipt.ID, t.receipt.Session, blocked)
	if e != nil {
		return Transition{}, e
	}
	next := t.next("wait")
	next.Signal, next.Reason = notice.Kind, notice.Reason
	if blocked != "" {
		next.Delay = 10
		t.notBefore = now.Add(10 * time.Second)
	}
	return next, nil
}

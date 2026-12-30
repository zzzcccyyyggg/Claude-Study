package orca

import "time"

func (s *terminalBinding) retire(handle string) {
	if s.retired == nil {
		s.retired = make(map[string]bool)
	}
	s.retired[handle] = true
}

// Relaunch consumes a simulated close result. A model change always replaces
// the binding, even when the previous owned terminal could not be closed.
// The caller should reject model changes while the session has active work.
func (b *Backend) Relaunch(session string, closed bool) string {
	if b.bindings == nil {
		b.bindings = make(map[string]*terminalBinding)
	}
	old := b.bindings[session]
	fresh := &terminalBinding{replace: true}
	b.bindings[session] = fresh
	if old == nil {
		return "ok"
	}
	fresh.mode, fresh.retired = old.mode, old.retired
	fresh.owner, fresh.physical = old.owner, old.physical
	for h := range old.owned {
		fresh.retire(h)
	}
	if old.mode == "own" && old.handle != "" {
		fresh.retire(old.handle)
		if !closed {
			return "close-failed"
		}
	}
	return "ok"
}

// Next previews the frame expected by Step, without opening a turn, reading
// a clock, reserving work, or consuming any observation. As with Step, use
// the backend and turn from one serialized loop. Delay is in whole seconds.
func (b *Backend) Next(q *Bridge, id string, t *Turn, now time.Time) (Transition, error) {
	if q == nil || t == nil {
		return Transition{}, ErrNotReady
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	i := q.index(id)
	if !q.head(i) {
		return Transition{}, ErrNotReady
	}
	p := &q.data.Queue[i]
	if t.receipt.ID != "" && (t.receipt.ID != id || t.receipt.Session != p.Receipt.Session || t.binding != b.bindings[p.Receipt.Session]) {
		return Transition{}, ErrConflict
	}
	if b.targets != nil {
		owner := p.Receipt.route()
		if s := b.bindings[p.Receipt.Session]; s != nil && s.owner != (route{}) && s.owner != owner {
			return Transition{}, ErrConflict
		}
		if _, err := b.targetSelector(owner); err != nil {
			return Transition{}, err
		}
	}
	phase := t.phase
	switch phase {
	case "", "open":
		if p.Phase != "queued" && !(p.Phase == "sending" && p.RetryID != "") {
			return Transition{}, ErrNotReady
		}
		phase = "open"
	case "list", "create", "relist", "before", "idle", "send":
		if p.Phase != "sending" {
			return Transition{}, ErrNotReady
		}
	case "wait", "after", "probe":
		if p.Phase != "sent" {
			return Transition{}, ErrNotReady
		}
	default:
		return Transition{}, ErrNotReady
	}
	v := t.transition(phase)
	if v.Handle != "" && (t.binding == nil || t.binding.handle != v.Handle) {
		return Transition{}, ErrConflict
	}
	if phase == "open" || phase == "send" {
		v.Retry = p.RetryID
	}
	due := p.Next
	if t.notBefore.After(due) {
		due = t.notBefore
	}
	if remaining := due.Sub(now); remaining > 0 {
		v.Delay = int(1 + (remaining-1)/time.Second)
	}
	return v, nil
}

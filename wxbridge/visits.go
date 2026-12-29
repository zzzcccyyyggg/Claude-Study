package wxbridge

import (
	"errors"
	"slices"
	"time"
)

const (
	VisitListEvery   = 20 * time.Second
	VisitEvery       = 5 * time.Minute
	VisitReadFirst   = 15 * time.Second
	VisitPrimeRetry  = time.Minute
	VisitRereadEvery = time.Minute
)

// VisitPeer belongs to an already authorized, ordered roster. Baseline
// refers to chat history, not the presence of a current screen image.
type VisitPeer struct {
	Name     string `json:"name"`
	Group    bool   `json:"group,omitempty"`
	Baseline bool   `json:"baseline,omitempty"`
}

// Current is the recognized chat name, never a raw OCR title. Unread and
// Mentions retain the observed list order. A nil Switchable permits all
// listed peers, while an explicitly empty slice permits no switches.
type VisitInput struct {
	Peers       []VisitPeer `json:"peers"`
	Current     string      `json:"current,omitempty"`
	OutboxTo    string      `json:"outbox_to,omitempty"`
	HasSnapshot bool        `json:"has_snapshot,omitempty"`
	ListChanged bool        `json:"list_changed,omitempty"`
	Idle        bool        `json:"idle,omitempty"`
	Paused      bool        `json:"paused,omitempty"`
	Unread      []string    `json:"unread,omitempty"`
	Mentions    []string    `json:"mentions,omitempty"`
	Failed      []string    `json:"failed,omitempty"`
	Switchable  []string    `json:"switchable"`
}

// Checked means the unread list was consulted. Attempts includes failed
// synthetic switches in order. A switch is not evidence of a valid title.
type VisitResult struct {
	Action     string   `json:"action"`
	Peer       string   `json:"peer,omitempty"`
	ViaMention string   `json:"via_mention,omitempty"`
	Checked    bool     `json:"checked,omitempty"`
	Reread     bool     `json:"reread,omitempty"`
	Attempts   []string `json:"attempts,omitempty"`
}

type visitClock struct {
	group           bool
	visited, failed bool
	last, failedAt  time.Time
}

// Visits tracks one bridge, with no shared timers across workspaces.
// Its zero value is ready for Step. Calls are serialized by the owner.
type Visits struct {
	order                         []string
	clocks                        map[string]visitClock
	switchable                    []string
	checked, read                 bool
	checkedAt, readAt, switchedAt time.Time
	target, mention, back         string
}

var errVisit = errors.New("invalid synthetic visit roster or peer")

func (v *Visits) Reset() { *v = Visits{} }

// Reconcile before selection so a removed peer or a change between group
// and private cannot inherit a pending return, mention or cooldown.
func (v *Visits) roster(q VisitInput) error {
	names := make([]string, 0, len(q.Peers))
	clocks := make(map[string]visitClock, len(q.Peers))
	changed := false
	for _, p := range q.Peers {
		if _, dup := clocks[p.Name]; dup || !validLabel(p.Name) {
			return errVisit
		}
		clock, ok := v.clocks[p.Name]
		if !ok || clock.group != p.Group {
			clock = visitClock{group: p.Group}
			changed = true
		}
		clocks[p.Name] = clock
		names = append(names, p.Name)
	}
	if changed || !slices.Equal(names, v.order) {
		v.checked = false
		retained := func(name string) bool {
			old, ok := v.clocks[name]
			current, exists := clocks[name]
			return ok && exists && old.group == current.group
		}
		if !retained(v.target) {
			if v.target != "" {
				v.back = ""
			}
			v.target, v.mention = "", ""
		}
		if !retained(v.back) {
			v.back = ""
		}
	}
	v.order, v.clocks = names, clocks
	v.switchable = slices.Clone(q.Switchable)
	return nil
}

func (v *Visits) attempt(r *VisitResult, name string, failed []string) bool {
	r.Attempts = append(r.Attempts, name)
	return (v.switchable == nil || slices.Contains(v.switchable, name)) && !slices.Contains(failed, name)
}

// Switched reports a successful external switch, e.g. before delivery.
// A real read, not a list selection, clears the read-first timer.
func (v *Visits) Switched(now time.Time, peer string) error {
	if _, ok := v.clocks[peer]; !ok {
		return errVisit
	}
	v.target, v.switchedAt, v.mention = peer, now, ""
	return nil
}

func (v *Visits) prime(now time.Time, q VisitInput, r *VisitResult) bool {
	for _, p := range q.Peers {
		if p.Baseline || p.Name == q.Current && !q.HasSnapshot {
			continue
		}
		clock := v.clocks[p.Name]
		if clock.failed && now.Sub(clock.failedAt) < VisitPrimeRetry {
			continue
		}
		if !v.attempt(r, p.Name, q.Failed) {
			clock.failed, clock.failedAt = true, now
			v.clocks[p.Name] = clock
			// One prime attempt per tick. The caller may still inspect
			// unread indicators and try the idle fallback on this tick.
			return false
		}
		r.Action, r.Peer = "prime", p.Name
		return true
	}
	return false
}

func (v *Visits) unread(now time.Time, q VisitInput, r *VisitResult) bool {
	if v.checked && !q.ListChanged && now.Sub(v.checkedAt) < VisitListEvery {
		return false
	}
	v.checked, v.checkedAt, r.Checked = true, now, true
	for i, names := range [][]string{q.Unread, q.Mentions} {
		for _, name := range names {
			c, ok := v.clocks[name]
			if !ok || name == q.Current || c.group != (i == 1) || !v.attempt(r, name, q.Failed) {
				continue
			}
			_ = v.Switched(now, name)
			if c.group {
				v.mention = name
			}
			v.checked = false
			r.Action, r.Peer, r.ViaMention = "switch-unread", name, v.mention
			return true
		}
	}
	return false
}

func (v *Visits) stale(now time.Time, q VisitInput, r *VisitResult) bool {
	if !q.Idle {
		return false
	}
	for _, p := range q.Peers {
		if p.Name == q.Current || p.Group {
			continue
		}
		c := v.clocks[p.Name]
		if !c.visited {
			c.visited, c.last = true, now
			v.clocks[p.Name] = c
			continue
		}
		if now.Sub(c.last) < VisitEvery {
			continue
		}
		c.last = now
		v.clocks[p.Name] = c
		if !v.attempt(r, p.Name, q.Failed) {
			return false
		}
		v.back = ""
		if !v.clocks[q.Current].group {
			v.back = q.Current
		}
		_ = v.Switched(now, p.Name)
		v.checked = false
		r.Action, r.Peer = "switch-visit", p.Name
		return true
	}
	return false
}

// Step selects a single action. A "prime" only requests a baseline read.
// The caller must check the destination title and commit that baseline
// separately before setting VisitPeer.Baseline on the next tick.
func (v *Visits) Step(now time.Time, q VisitInput) (VisitResult, error) {
	if err := v.roster(q); err != nil {
		return VisitResult{}, err
	}
	r := VisitResult{Action: "idle"}
	if len(q.Peers) == 0 {
		v.Reset()
		return r, nil
	}
	c, ok := v.clocks[q.Current]
	if !ok {
		if q.Paused {
			return r, nil
		}
		want := q.OutboxTo
		if _, listed := v.clocks[want]; !listed {
			want = q.Peers[0].Name
		}
		r.Action, r.Peer = "switch-wanted", want
		if !v.attempt(&r, want, q.Failed) {
			r.Action = "wrong-chat"
		}
		return r, nil
	}
	readFirst := v.target != "" && now.Sub(v.switchedAt) < VisitReadFirst
	if len(q.Peers) > 1 && !q.Paused && !readFirst {
		if v.prime(now, q, &r) || v.unread(now, q, &r) || v.stale(now, q, &r) {
			return r, nil
		}
	}
	r.Action, r.Peer = "read", q.Current
	r.Reread = q.Idle && v.read && now.Sub(v.readAt) >= VisitRereadEvery
	if v.mention == q.Current {
		r.ViaMention = v.mention
	}
	// A tick spent on this chat counts as a visit even if a changing
	// screen postpones the final read and AfterRead until the next tick.
	c = v.clocks[q.Current]
	c.visited, c.last = true, now
	v.clocks[q.Current] = c
	return r, nil
}

// AfterRead consumes the pending mention and return point exactly once.
// Only an actual new message prevents an idle visit from returning.
// A failed return is not retried on the following read.
func (v *Visits) AfterRead(now time.Time, peer string, handled bool, failed []string) (VisitResult, error) {
	c, ok := v.clocks[peer]
	if !ok {
		return VisitResult{}, errVisit
	}
	r := VisitResult{Action: "read", Peer: peer}
	if v.mention == peer {
		r.ViaMention = peer
	}
	c.visited, c.last = true, now
	v.clocks[peer] = c
	v.read, v.readAt = true, now
	back := v.back
	v.target, v.mention, v.back = "", "", ""
	if _, ok := v.clocks[back]; !ok || handled || peer == back {
		return r, nil
	}
	if v.attempt(&r, back, failed) {
		_ = v.Switched(now, back)
		r.Action, r.Peer = "switch-back", back
	}
	return r, nil
}

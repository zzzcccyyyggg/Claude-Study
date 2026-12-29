package orca

import (
	"slices"
	"time"
	"unicode/utf8"
)

// Progress describes the local handoff. RetryID is an opaque receipt for
// a previous attempt. It never grants permission to run the text again.
type Progress struct {
	Phase, Reason, RetryID string
	Failures               int
	Next                   time.Time
}

func (b *Bridge) Progress(id string) (Progress, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.index(id)
	if i < 0 {
		return Progress{}, false
	}
	q := b.data.Queue[i]
	return Progress{q.Phase, q.Reason, q.RetryID, q.Failures, q.Next}, true
}

// The upstream retry identifier is opaque and bounded in Unicode
// characters. Applying the byte limit for route labels can lose the
// only valid receipt for a non-ASCII request.
func validRetry(id string) bool {
	return id != "" && utf8.ValidString(id) && utf8.RuneCountInString(id) <= 200
}
func transient(reason string) bool {
	switch reason {
	case "busy", "unreachable", "blocked", "starting":
		return true
	}
	return false
}

// Fail distinguishes an unsubmitted request from an uncertain handoff,
// and from a collection failure after acceptance.
func (b *Bridge) Fail(id, reason, retryID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fail(b.index(id), reason, retryID)
}
func (b *Bridge) fail(i int, reason, retryID string) error {
	if !b.head(i) {
		return ErrNotReady
	}
	q := &b.data.Queue[i]
	if q.Phase == "queued" {
		return ErrNotReady
	}
	if retryID != "" && (!validRetry(retryID) || q.Phase == "sent") {
		return ErrInvalid
	}
	if q.RetryID != "" && retryID != "" && q.RetryID != retryID {
		return ErrConflict
	}
	if !transient(reason) {
		switch reason {
		case "no-terminal", "not-agent", "no-worktree", "launch-failed", "rejected", "internal":
			b.finish(i, "error", "本次请求未能完成（"+reason+"）。")
			return nil
		default:
			return ErrInvalid
		}
	}
	if q.Phase != "sent" {
		if retryID != "" {
			q.RetryID = retryID
		}
		if q.RetryID == "" {
			q.Phase = "queued"
		}
	}
	delays := [...]int{10, 30, 60, 120, 300}
	q.Reason = reason
	q.Next = b.now().Add(time.Duration(delays[min(q.Failures, len(delays)-1)]) * time.Second)
	q.Failures = min(q.Failures+1, len(delays))
	return nil
}

// Confirm records the receipt of an attempted handoff. Confirming a retry
// requires the same ID the caller recorded when delivery became uncertain.
func (b *Bridge) Confirm(id, retryID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.confirm(b.index(id), retryID)
}
func (b *Bridge) confirm(i int, retryID string) error {
	if !b.head(i) || b.data.Queue[i].Phase != "sending" {
		return ErrNotReady
	}
	q := &b.data.Queue[i]
	if q.RetryID != retryID {
		return ErrConflict
	}
	q.Phase = "sent"
	q.Sent = b.now()
	q.Next = time.Time{}
	q.RetryID, q.Reason, q.Failures = "", "", 0
	return nil
}

// Observation is a typed, synthetic response from the owner of the local
// workflow. No terminal input, subprocess, host or account is accessed.
type Observation struct {
	Accepted                         bool
	RequestID, Observation, Provider string
	Stages                           []string
}

func (b *Bridge) Observe(id string, o Observation) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.index(id)
	if !b.head(i) || b.data.Queue[i].Phase != "sending" {
		return ErrNotReady
	}
	if o.RequestID != "" && !validRetry(o.RequestID) {
		return ErrInvalid
	}
	previous := b.data.Queue[i].RetryID
	if previous != "" && previous != o.RequestID {
		return ErrConflict
	}
	switch {
	case !o.Accepted:
		return b.fail(i, "rejected", "")
	case o.Observation == "permission":
		return b.fail(i, "blocked", o.RequestID)
	case o.Observation == "incarnation_replaced":
		return b.fail(i, "no-terminal", "")
	case slices.Contains(o.Stages, "turn_started") || o.Provider == "old-host" || o.Provider == "unsupported" || o.Observation == "unsupported":
		return b.confirm(i, previous)
	default:
		return b.fail(i, "busy", o.RequestID)
	}
}

// Notice is returned to the owner, never put into the group outbox.
// The owner can choose where to display individual progress indications.
type Notice struct {
	RequestID, Session, Kind, Reason string
	Elapsed                          time.Duration
}

// Waiting consumes one synthetic non-idle observation, including a regular
// polling timeout. It never resends the request or confirms a prompt.
func (b *Bridge) Waiting(id, session, prompt string) (Notice, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.index(id)
	if !b.head(i) || b.data.Queue[i].Phase != "sent" {
		return Notice{}, ErrNotReady
	}
	q := &b.data.Queue[i]
	if session != q.Receipt.Session {
		return Notice{}, ErrConflict
	}
	if prompt != "" && !label(prompt) {
		return Notice{}, ErrInvalid
	}
	elapsed := max(0, b.now().Sub(q.Sent))
	if prompt != "" {
		if q.Prompt == prompt {
			return Notice{}, nil
		}
		q.Prompt = prompt
		return Notice{RequestID: id, Session: session, Kind: "blocked", Reason: prompt, Elapsed: elapsed}, nil
	}
	q.Prompt = ""
	due := 3 * time.Minute
	if q.Reminder > 0 {
		due = time.Duration(q.Reminder) * 10 * time.Minute
	}
	if q.Reminder >= 6 || elapsed < due {
		return Notice{}, nil
	}
	q.Reminder = min(6, max(q.Reminder+1, int(elapsed/(10*time.Minute))))
	return Notice{RequestID: id, Session: session, Kind: "waiting", Elapsed: elapsed}, nil
}

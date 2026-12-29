package orca

import "time"

// TargetBackoff survives cancellation of a queued send. It carries no
// content or receipt, and is bound to one session of one local bridge.
type TargetBackoff struct {
	owner    *Bridge
	session  string
	reason   string
	failures int
	next     time.Time
}

// PendingBackoff captures only delays before a handoff. An uncertain
// handoff or a retry ID belongs to the actual request and cannot move.
func (b *Bridge) PendingBackoff(id string) (TargetBackoff, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.index(id)
	if i < 0 {
		return TargetBackoff{}, false
	}
	v := b.data.Queue[i]
	if v.Phase != "queued" || v.RetryID != "" || !transient(v.Reason) || v.Failures == 0 {
		return TargetBackoff{}, false
	}
	return TargetBackoff{b, v.Receipt.Session, v.Reason, v.Failures, v.Next}, true
}

// ResumeBackoff transfers the deadline and the next delay step to a
// fresh head. The caller owns the saved value until this succeeds.
func (b *Bridge) ResumeBackoff(id string, saved TargetBackoff) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.index(id)
	if i < 0 || saved.owner != b {
		return false
	}
	v := &b.data.Queue[i]
	if v.Receipt.Session != saved.session || v.Phase != "queued" || v.Failures != 0 || v.RetryID != "" {
		return false
	}
	for _, q := range b.data.Queue[:i] {
		if q.Receipt.Session == saved.session {
			return false
		}
	}
	v.Failures, v.Reason, v.Next = saved.failures, saved.reason, saved.next
	return true
}

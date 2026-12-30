package orca

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

const maxSnapshot = 64 << 20

// Snapshot returns a self-contained copy. The owner decides whether to keep
// these synthetic events in memory or store them in a private temporary area.
func (b *Bridge) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	raw, e := json.Marshal(b.data)
	if e != nil || len(raw) > maxSnapshot {
		return nil, ErrSnapshot
	}
	return raw, nil
}

func validID(s, prefix string, seq uint64) bool {
	if !strings.HasPrefix(s, prefix) || len(s) != len(prefix)+12 {
		return false
	}
	n, e := strconv.ParseUint(s[len(prefix):], 16, 64)
	return e == nil && n > 0 && n <= seq
}

func (j *journal) valid() bool {
	if j.Schema != 1 || j.Sequence > 1<<48-1 || len(j.History) > historyLimit || j.Blocked == nil {
		return false
	}
	for w, off := range j.Blocked {
		if !label(w) || !off {
			return false
		}
	}
	sessions := make(map[route]string)
	handles := make(map[string]bool)
	for _, s := range j.Sessions {
		if !s.Route.valid() || !label(s.Session) || sessions[s.Route] != "" || handles[s.Session] {
			return false
		}
		sessions[s.Route] = s.Session
		handles[s.Session] = true
	}
	pending := make(map[string]bool)
	known := make(map[string]route)
	tokens := make(map[[3]string]bool)
	validate := func(r Receipt, token string) bool {
		if !validID(r.ID, "req-", j.Sequence) || !r.route().valid() || sessions[r.route()] != r.Session || r.Session == "" ||
			!validText(r.Text) || strings.TrimSpace(r.Text) == "" || r.Position < 1 || r.Position > QueueLimit || r.Duplicate {
			return false
		}
		if _, seen := known[r.ID]; seen {
			return false
		}
		known[r.ID] = r.route()
		if token != "" {
			key := [3]string{r.Workspace, r.Sender, token}
			if !label(token) || tokens[key] {
				return false
			}
			tokens[key] = true
		}
		return true
	}
	counts := make(map[string]int)
	for _, q := range j.Queue {
		r := q.Receipt
		if !validate(r, q.MessageID) {
			return false
		}
		counts[r.Session]++
		if counts[r.Session] > QueueLimit || counts[r.Session] > 1 && q.Phase != "queued" {
			return false
		}
		if q.Phase != "queued" && q.Phase != "sending" && q.Phase != "sent" {
			return false
		}
		if q.RetryID != "" && (q.Phase != "sending" || !validRetry(q.RetryID)) {
			return false
		}
		if q.Reminder < 0 || q.Reminder > 6 || q.Prompt != "" && !label(q.Prompt) {
			return false
		}
		if q.Phase != "sent" && (!q.Sent.IsZero() || q.Reminder != 0 || q.Prompt != "") {
			return false
		}
		if q.Failures < 0 || q.Failures > 5 || q.Reason != "" && !transient(q.Reason) {
			return false
		}
		pending[r.ID] = true
	}
	for _, q := range j.History {
		if q.MessageID == "" || !validate(q.Receipt, q.MessageID) {
			return false
		}
	}
	replies := make(map[string]bool)
	for _, m := range j.Outbox {
		r := route{m.Workspace, m.Sender, m.Agent}
		if !validID(m.ID, "out-", j.Sequence) || !validID(m.RequestID, "req-", j.Sequence) || !r.valid() ||
			sessions[r] != m.Session || m.Session == "" || !validText(m.Text) || m.Kind != "answer" && m.Kind != "error" ||
			replies[m.ID] || pending[m.RequestID] {
			return false
		}
		if original, ok := known[m.RequestID]; ok && r != original {
			return false
		}
		replies[m.ID] = true
		pending[m.RequestID] = true
	}
	return true
}

func Restore(raw []byte) (*Bridge, error) { return RestoreWithClock(raw, time.Now) }
func RestoreWithClock(raw []byte, now func() time.Time) (*Bridge, error) {
	return RestoreWithPendingJobs(raw, now, nil)
}

// RestoreWithPendingJobs keeps a direct submission in flight only when the
// caller still has a station job for the exact queue head returned by Pending.
// A retry token or an accepted assistant request already has its own receipt.
func RestoreWithPendingJobs(raw []byte, now func() time.Time, keep []Receipt) (*Bridge, error) {
	if len(raw) > maxSnapshot {
		return nil, ErrSnapshot
	}
	b := NewWithClock(now)
	var j journal
	if json.Unmarshal(raw, &j) != nil || !j.valid() {
		return nil, ErrSnapshot
	}
	// Snapshots use a single canonical encoding. Reject duplicate keys,
	// unknown fields and accidental edits to field names before publishing.
	canonical, e := json.Marshal(j)
	if e != nil || !bytes.Equal(bytes.TrimSpace(raw), canonical) {
		return nil, ErrSnapshot
	}
	if len(keep) > len(j.Queue) {
		return nil, ErrSnapshot
	}
	jobs := make(map[string]Receipt, len(keep))
	for _, r := range keep {
		if _, exists := jobs[r.ID]; exists {
			return nil, ErrSnapshot
		}
		jobs[r.ID] = r
	}
	b.data = j
	for i := 0; i < len(b.data.Queue); {
		q := b.data.Queue[i]
		uncertain := q.Phase == "sending" && q.RetryID == ""
		if expected, ok := jobs[q.Receipt.ID]; ok {
			// A promoted head may have entered the queue at position > 1.
			// valid() requires every sending item to be first in its session.
			q.Receipt.Position = 1
			if !uncertain || q.Receipt != expected {
				return nil, ErrSnapshot
			}
			delete(jobs, expected.ID)
		} else if uncertain {
			b.finish(i, "error", "上次提交的结果无法确认，已停止自动重发。")
			continue
		}
		i++
	}
	if len(jobs) != 0 {
		return nil, ErrSnapshot
	}
	return b, nil
}

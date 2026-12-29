// Package orca models message dispatch with synthetic session handles.
// It has no transport. Request and reply text are always inert data.
package orca

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	QueueLimit   = 5
	historyLimit = 500
	textLimit    = 1 << 20
)

var (
	ErrInvalid     = errors.New("invalid message or route")
	ErrFull        = errors.New("target queue is full")
	ErrConflict    = errors.New("message ID or session is already bound")
	ErrUnavailable = errors.New("workspace link is disabled")
	ErrNotReady    = errors.New("request is not the current queue head")
	ErrSnapshot    = errors.New("invalid bridge snapshot")
)

// Sender is a stable conversation key, e.g. a private contact or a group
// thread. A group member's display name is supplied separately to Split.
type Receipt struct {
	ID, Workspace, Sender, Agent, Session, Text string
	Duplicate                                   bool
	Position                                    int // one-based at admission, independent of subsequent progress
}
type Reply struct {
	ID, RequestID, Workspace, Sender, Agent, Session, Text, Kind string
}
type route struct{ Workspace, Sender, Agent string }

func (r Receipt) route() route { return route{r.Workspace, r.Sender, r.Agent} }

type binding struct {
	Route   route
	Session string
}
type request struct {
	Sent                              time.Time
	Reminder                          int
	Prompt                            string
	Receipt                           Receipt
	MessageID, Phase, RetryID, Reason string
	Failures                          int
	Next                              time.Time
}
type history struct {
	Receipt   Receipt
	MessageID string
}
type journal struct {
	Schema   int
	Sequence uint64
	Sessions []binding
	Blocked  map[string]bool
	Queue    []request
	History  []history
	Outbox   []Reply
}
type Bridge struct {
	mu   sync.Mutex
	now  func() time.Time
	data journal
}

func New() *Bridge { return NewWithClock(time.Now) }
func NewWithClock(now func() time.Time) *Bridge {
	if now == nil {
		now = time.Now
	}
	return &Bridge{now: now, data: journal{Schema: 1, Blocked: make(map[string]bool)}}
}

// NewForAllocation keeps synthetic identifiers separate across restarted
// allocations. The first queue retains the legacy numbering.
func NewForAllocation(now func() time.Time, n uint32) *Bridge {
	b := NewWithClock(now)
	b.data.Sequence = uint64(n) << 24
	return b
}

func label(v string) bool {
	return v != "" && len(v) <= 256 && strings.TrimSpace(v) == v && utf8.ValidString(v) && strings.IndexFunc(v, unicode.IsControl) < 0
}
func validText(s string) bool {
	return len(s) <= textLimit && utf8.ValidString(s) && strings.IndexByte(s, 0) < 0
}
func (r route) valid() bool { return label(r.Workspace) && label(r.Sender) && label(r.Agent) }

func (b *Bridge) next(prefix string) string {
	b.data.Sequence++
	return fmt.Sprintf("%s%012x", prefix, b.data.Sequence)
}

func (b *Bridge) session(r route) string {
	for _, entry := range b.data.Sessions {
		if entry.Route == r {
			return entry.Session
		}
	}
	return ""
}

// EnsureSession reserves a stable target identity without submitting a
// request. A replacement terminal stays bound to the same dispatch queue.
func (b *Bridge) EnsureSession(workspace, sender, agent string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := route{workspace, sender, agent}
	if !r.valid() {
		return "", ErrInvalid
	}
	if b.data.Blocked[workspace] {
		return "", ErrUnavailable
	}
	return b.ensureSession(r), nil
}
func (b *Bridge) ensureSession(r route) string {
	handle := b.session(r)
	if handle == "" {
		for {
			handle = b.next("session-")
			used := false
			for _, entry := range b.data.Sessions {
				if entry.Session == handle {
					used = true
					break
				}
			}
			if !used {
				break
			}
		}
		b.data.Sessions = append(b.data.Sessions, binding{r, handle})
	}
	return handle
}

// Bind accepts only a unique synthetic handle. It cannot take over another
// conversation's session or redirect work already accepted on this route.
func (b *Bridge) Bind(workspace, sender, agent, handle string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := route{workspace, sender, agent}
	if !r.valid() || !label(handle) {
		return ErrInvalid
	}
	for _, entry := range b.data.Sessions {
		if entry.Route == r && entry.Session == handle {
			return nil
		}
		if entry.Route == r || entry.Session == handle {
			return ErrConflict
		}
	}
	b.data.Sessions = append(b.data.Sessions, binding{r, handle})
	return nil
}

// SetAvailable models the owner enabling or disabling the link. It never
// opens a connection. Existing requests stay queued while the link is down.
func (b *Bridge) SetAvailable(workspace string, enabled bool) error {
	if !label(workspace) {
		return ErrInvalid
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if enabled {
		delete(b.data.Blocked, workspace)
	} else {
		b.data.Blocked[workspace] = true
	}
	return nil
}

func (b *Bridge) Submit(workspace, sender, agent, text string) (Receipt, error) {
	return b.submit("", route{workspace, sender, agent}, text)
}
func (b *Bridge) SubmitOnce(messageID, workspace, sender, agent, text string) (Receipt, error) {
	if !label(messageID) {
		return Receipt{}, ErrInvalid
	}
	return b.submit(messageID, route{workspace, sender, agent}, text)
}
func (b *Bridge) submit(token string, r route, text string) (Receipt, error) {
	if !r.valid() || !validText(text) || strings.TrimSpace(text) == "" {
		return Receipt{}, ErrInvalid
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.data.Blocked[r.Workspace] {
		return Receipt{}, ErrUnavailable
	}
	match := func(v Receipt, key string) bool {
		return token != "" && key == token && v.Workspace == r.Workspace && v.Sender == r.Sender
	}
	duplicate := func(v Receipt) (Receipt, error) {
		if v.Agent != r.Agent || v.Text != text {
			return Receipt{}, ErrConflict
		}
		v.Duplicate = true
		return v, nil
	}
	ahead := 0
	for _, item := range b.data.Queue {
		if match(item.Receipt, item.MessageID) {
			return duplicate(item.Receipt)
		}
		if item.Receipt.route() == r {
			ahead++
		}
	}
	if token != "" {
		for _, old := range b.data.History {
			if match(old.Receipt, old.MessageID) {
				return duplicate(old.Receipt)
			}
		}
	}
	if ahead >= QueueLimit {
		return Receipt{}, ErrFull
	}
	handle := b.ensureSession(r)
	v := Receipt{ID: b.next("req-"), Workspace: r.Workspace, Sender: r.Sender, Agent: r.Agent, Session: handle, Text: text, Position: ahead + 1}
	b.data.Queue = append(b.data.Queue, request{Receipt: v, MessageID: token, Phase: "queued"})
	return v, nil
}

func (b *Bridge) index(id string) int {
	for i := range b.data.Queue {
		if b.data.Queue[i].Receipt.ID == id {
			return i
		}
	}
	return -1
}
func (b *Bridge) head(i int) bool {
	if i < 0 {
		return false
	}
	v := b.data.Queue[i].Receipt
	if b.data.Blocked[v.Workspace] {
		return false
	}
	for _, earlier := range b.data.Queue[:i] {
		if earlier.Receipt.Session == v.Session {
			return false
		}
	}
	return true
}
func (b *Bridge) ready(i int) bool {
	return b.head(i) && b.data.Queue[i].Phase == "queued" && !b.now().Before(b.data.Queue[i].Next)
}
func (b *Bridge) Ready(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ready(b.index(id))
}

// Begin claims an eligible request exactly once. Use this instead of the
// read-only Ready check before performing any local action.
func (b *Bridge) Begin(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.index(id)
	if !b.ready(i) {
		return false
	}
	b.data.Queue[i].Phase = "sending"
	return true
}

func (b *Bridge) retire(i int) {
	old := b.data.Queue[i]
	if old.MessageID != "" {
		b.data.History = append(b.data.History, history{old.Receipt, old.MessageID})
		if len(b.data.History) > historyLimit {
			b.data.History[0] = history{}
			b.data.History = b.data.History[1:]
		}
	}
	copy(b.data.Queue[i:], b.data.Queue[i+1:])
	last := len(b.data.Queue) - 1
	b.data.Queue[last] = request{}
	b.data.Queue = b.data.Queue[:last]
}
func (b *Bridge) finish(i int, kind, text string) {
	r := b.data.Queue[i].Receipt
	b.data.Outbox = append(b.data.Outbox, Reply{ID: b.next("out-"), RequestID: r.ID, Workspace: r.Workspace, Sender: r.Sender, Agent: r.Agent, Session: r.Session, Text: text, Kind: kind})
	b.retire(i)
}

// Complete commits the reply and retires the request in the same critical
// section. An uncertain delivery needs a matching receipt before completion.
func (b *Bridge) Complete(id, text string) error {
	if !validText(text) {
		return ErrInvalid
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.index(id)
	if !b.head(i) {
		return ErrNotReady
	}
	q := b.data.Queue[i]
	if q.RetryID != "" || q.Phase == "queued" && !b.ready(i) {
		return ErrNotReady
	}
	b.finish(i, "answer", text)
	return nil
}

// Interrupt cancels one local request by ID. A late answer is rejected.
func (b *Bridge) Interrupt(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.index(id)
	if i < 0 {
		return false
	}
	b.retire(i)
	return true
}

// Stop mirrors a thread-wide stop. Already submitted requests remain
// collectable. The return value counts only unsent requests removed.
func (b *Bridge) Stop(workspace, sender, agent string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := route{workspace, sender, agent}
	dropped := 0
	for i := len(b.data.Queue) - 1; i >= 0; i-- {
		q := b.data.Queue[i]
		if q.Receipt.route() == r && q.Phase == "queued" {
			b.retire(i)
			dropped++
		}
	}
	return dropped
}

// PendingReply looks up a finished request without changing delivery order.
func (b *Bridge) PendingReply(requestID string) (Reply, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.data.Outbox {
		if r.RequestID == requestID {
			return r, true
		}
	}
	return Reply{}, false
}

func (b *Bridge) Peek() (Reply, bool) { return b.PeekExcept(nil) }
func (b *Bridge) Ack(id string) bool  { return b.AckExcept(id, nil) }

// PeekExcept temporarily skips suspended requests, preserving their order
// and receipts until their file grants become available again.
func (b *Bridge) PeekExcept(suspended map[string]bool) (Reply, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, msg := range b.data.Outbox {
		if !suspended[msg.RequestID] {
			return msg, true
		}
	}
	return Reply{}, false
}

// AckExcept can retire only the first eligible reply. Never accept an
// arbitrary ID from a different position, even with an explicit grant.
func (b *Bridge) AckExcept(id string, suspended map[string]bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, msg := range b.data.Outbox {
		if suspended[msg.RequestID] {
			continue
		}
		if msg.ID != id {
			return false
		}
		out := b.data.Outbox
		copy(out[i:], out[i+1:])
		out[len(out)-1] = Reply{}
		b.data.Outbox = out[:len(out)-1]
		return true
	}
	return false
}

// Drain transfers all pending replies to an in-memory owner. Use Peek
// and Ack instead when delivery can fail and must be retried.
func (b *Bridge) Drain() []Reply {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.data.Outbox
	b.data.Outbox = nil
	return out
}

// Pending returns immutable copies of queued and in-flight requests in
// admission order. A restored owner can rediscover IDs without re-submission.
func (b *Bridge) Pending() []Receipt {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]Receipt, len(b.data.Queue))
	positions := make(map[string]int)
	for i, q := range b.data.Queue {
		out[i] = q.Receipt
		positions[q.Receipt.Session]++
		out[i].Position = positions[q.Receipt.Session]
	}
	return out
}

package orca

import (
	"encoding/json"
	"strings"
	"time"
)

// Backend consumes observations from one serialized event loop. It never
// launches programs, approves prompts, or connects to a live shell.
type Backend struct {
	legacySubmittedText bool
	bindings            map[string]*terminalBinding
	isolated            bool
	worktree            string
	targets             *TargetConfig
}

// SetLegacySubmittedText keeps through-v34 snapshots and screen reads
// tied to the unadapted queue entry. Set this before send or restore.
// Once accepted, a turn keeps its own copy across subsequent upgrades.
func (b *Backend) SetLegacySubmittedText(legacy bool) {
	b.legacySubmittedText = legacy
}

// NewIsolatedBackend only reuses panes created on this binding. A matching
// title alone must never hand a new process an existing operator terminal.
func NewIsolatedBackend() Backend { return Backend{isolated: true} }

func (b *Backend) OwnedHandle(session string) string {
	s := b.bindings[session]
	if s != nil && s.mode == "own" && s.owned[s.handle] && !s.retired[s.handle] {
		return s.handle
	}
	return ""
}

// RetainedPane only recognizes a pane created by this offline binding
// before its owner switched to attach. An observed title cannot grant it.
func (b *Backend) RetainedPane(session, handle string) bool {
	s := b.bindings[session]
	return !b.isolated && s != nil && s.mode == "attach" && s.handle == handle && s.owned[handle] && !s.retired[handle]
}

type terminalBinding struct {
	owner            route
	physical         string
	handle, mode     string
	created, lastTry time.Time
	replace          bool
	owned, retired   map[string]bool
}
type Turn struct {
	engine               string
	restoredRetry        string
	unabridged           string
	withheld             bool
	receipt              Receipt
	binding              *terminalBinding
	mode, phase, handle  string
	baseline             []string
	submitted, notBefore time.Time
	previous             map[string]bool
	startup              startupWindow
	idleAt               time.Time
	// Live only for a continuous collection attempt. A native sent entry
	// restores the screen and submission time but starts a new observation.
	collectSince *time.Time
}

// ConsumeArchiveSource returns a copy only when display formatting removed
// process annotations. The bool marks a withheld reply with no raw copy.
func (t *Turn) ConsumeArchiveSource() (string, bool) {
	text, blocked := t.unabridged, t.withheld
	t.unabridged, t.withheld = "", false
	return text, blocked
}

// SetChatEngine pins the screen dialect without changing the queue key.
func (t *Turn) SetChatEngine(engine string) error {
	if (engine != "claude" && engine != "codex") || (t.engine != "" && engine != t.engine) {
		return ErrInvalid
	}
	t.engine = engine
	return nil
}

func (t *Turn) screenAgent() string {
	if t.engine != "" {
		return t.engine
	}
	return t.receipt.Agent
}

type Frame struct {
	Kind     string          `json:"kind"`
	Mode     string          `json:"mode,omitempty"`
	Handle   string          `json:"handle,omitempty"`
	Retry    string          `json:"retry,omitempty"`
	Envelope json.RawMessage `json:"envelope,omitempty"`
	echoKey  func(string) string
}

// WithEchoComparison lets the message bridge supply its existing Unicode
// comparison key for one synthetic after-screen, without an import cycle.
// A recorded envelope cannot set this function or alter a pane binding.
func (f Frame) WithEchoComparison(key func(string) string) Frame {
	f.echoKey = key
	return f
}

type Transition struct {
	Next   string `json:"next"`
	Handle string `json:"handle,omitempty"`
	Reason string `json:"reason,omitempty"`
	Retry  string `json:"retry,omitempty"`
	Signal string `json:"signal,omitempty"`
	Delay  int    `json:"delay,omitempty"`
	// Only the recorder needs to know which extractor to replay.
	EchoChanged bool `json:"-"`
}

func (b *Backend) Forget(session string) { delete(b.bindings, session) }
func (t *Turn) next(phase string) Transition {
	t.phase = phase
	return t.transition(phase)
}
func (t *Turn) transition(phase string) Transition {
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
	t.collectSince = nil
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
func (b *Backend) accept(t *Turn, state *terminalBinding, handle string, now time.Time, created, legacy bool) (Transition, error) {
	if !terminalID.MatchString(handle) {
		return Transition{}, ErrInvalid
	}
	if t.mode == "own" && (state.retired[handle] || (state.replace || b.isolated) && t.previous[handle]) {
		return Transition{}, ErrConflict
	}
	for key, other := range b.bindings {
		if other.handle == handle && key != t.receipt.Session {
			return Transition{}, ErrConflict
		}
	}
	claimed := t.mode == "own" && state.handle != handle
	t.handle = handle
	state.handle = handle
	if t.mode == "own" {
		if state.owned == nil {
			state.owned = make(map[string]bool)
		}
		state.owned[handle] = true
		state.replace = false
	}
	if created {
		state.created = now
		t.startup.fresh = true
		if !legacy {
			state.created = state.lastTry
		}
	} else if !legacy && claimed {
		state.created = now
	}
	t.previous = nil
	return t.next("before"), nil
}
func (b *Backend) listed(t *Turn, q *Bridge, now time.Time, state *terminalBinding, items []Terminal, retry string, legacy bool) (Transition, error) {
	if t.restoredRetry != "" {
		// A saved retry is already tied to one pane. Never create or
		// adopt a replacement even when its title is identical.
		matches := 0
		for _, item := range items {
			if item.Handle == t.handle {
				if !item.Connected || item.Title != t.receipt.Sender {
					return t.fail(q, now, "no-terminal", "")
				}
				matches++
			}
		}
		if matches != 1 || state.handle != t.handle || !state.owned[t.handle] || state.retired[t.handle] {
			return t.fail(q, now, "no-terminal", "")
		}
		return t.next("before"), nil
	}
	live := map[string]bool{}
	matches := []string{}
	replacing := state.replace && t.mode == "own" && t.phase == "list"
	if b.isolated {
		// A disconnected pane can reappear. A successful create may not
		// name any handle already present, including disconnected ones.
		for _, item := range items {
			if item.Handle != "" && item.Handle == state.handle {
				if item.Title != t.receipt.Sender || !b.MatchesTarget(t.receipt.Session, t.receipt.Workspace, t.receipt.Agent, item.Title, item.Worktree) {
					state.retire(state.handle)
					state.handle = ""
					return t.fail(q, now, "no-terminal", "")
				}
			} else if terminalID.MatchString(item.Handle) {
				state.retire(item.Handle)
			}
		}
	}
	if !legacy && t.mode == "own" && t.phase == "list" && !replacing {
		items = uniqueLive(items)
	}
	for _, item := range items {
		// During replacement a same-title entry seen before creation is
		// never the new terminal, even if it reconnects on the relist.
		if replacing && item.Title == t.receipt.Sender && terminalID.MatchString(item.Handle) {
			state.retire(item.Handle)
		}
		if !item.Connected {
			continue
		}
		live[item.Handle] = true
		if t.mode == "attach" {
			if strings.Contains(strings.ToLower(item.Title), strings.ToLower(t.receipt.Sender)) {
				matches = append(matches, item.Handle)
			}
		} else if !replacing && !b.isolated && item.Title == t.receipt.Sender && !t.previous[item.Handle] && !state.retired[item.Handle] {
			matches = append(matches, item.Handle)
		}
	}
	if t.phase == "relist" {
		if len(matches) != 1 {
			return t.fail(q, now, "launch-failed", "")
		}
		return b.accept(t, state, matches[0], now, true, legacy)
	}
	if retry != "" {
		if t.handle == "" || state.handle != t.handle || !live[t.handle] {
			return t.fail(q, now, "no-terminal", "")
		}
		return t.next("before"), nil
	}
	if t.mode == "own" && !state.replace && live[state.handle] && !state.retired[state.handle] {
		return b.accept(t, state, state.handle, now, false, legacy)
	}
	if len(matches) == 1 {
		return b.accept(t, state, matches[0], now, false, legacy)
	}
	if !legacy {
		state.handle = ""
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

func (b *Backend) start(q *Bridge, id string, t *Turn, p Progress, f Frame, legacy bool) (Transition, error) {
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
	if b.isolated && mode != "own" || mode != "own" && mode != "attach" || t.mode != "" && mode != t.mode {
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
	if t.binding != nil && t.binding != b.bindings[r.Session] {
		return Transition{}, ErrConflict
	}
	if previous := b.bindings[r.Session]; b.isolated && previous != nil && previous.owner != (route{}) && previous.owner != r.route() {
		return Transition{}, ErrConflict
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
	t.binding = b.bindings[r.Session]
	if b.isolated {
		t.binding.owner = r.route()
	}
	t.startup = startupWindow{}
	cached := !legacy && mode == "attach" && t.binding.mode == mode && t.binding.handle != "" && !t.binding.retired[t.binding.handle]
	t.binding.mode = mode
	if cached && (p.RetryID == "" || t.handle == t.binding.handle) {
		t.handle = t.binding.handle
		return t.next("before"), nil
	}
	return t.next("list"), nil
}

// Step binds each reply to the expected phase, queue head and terminal.
// The caller owns the clock and must recheck workspace access on each step.
func (b *Backend) Step(q *Bridge, now time.Time, id string, t *Turn, f Frame) (Transition, error) {
	return b.step(q, now, id, t, f, currentReply, false)
}

// StepV5 replays recorded responses from the earlier observation protocol.
func (b *Backend) StepV5(q *Bridge, now time.Time, id string, t *Turn, f Frame) (Transition, error) {
	return b.step(q, now, id, t, f, replyV5, false)
}

// StepV11 replays the previous screen process filter without changing
// terminal ownership, timing or observation protocol.
func (b *Backend) StepV11(q *Bridge, now time.Time, id string, t *Turn, f Frame) (Transition, error) {
	return b.step(q, now, id, t, f, replyV11, false)
}

// StepCollect consumes a post-submit observation. Use it for every wait,
// probe and after frame of a collection. Only an empty reply uses this
// attempt's elapsed time. Waiting notices still use the original receipt.
func (b *Backend) StepCollect(q *Bridge, now time.Time, id string, t *Turn, f Frame) (Transition, error) {
	return b.stepCollect(q, now, id, t, f, currentReply)
}

// StepCollectV11 keeps the old process filtering for recorded collections.
func (b *Backend) StepCollectV11(q *Bridge, now time.Time, id string, t *Turn, f Frame) (Transition, error) {
	return b.stepCollect(q, now, id, t, f, replyV11)
}

func (b *Backend) stepCollect(q *Bridge, now time.Time, id string, t *Turn, f Frame, version replyVersion) (Transition, error) {
	need, err := b.Next(q, id, t, now)
	if err != nil {
		return Transition{}, err
	}
	if need.Delay != 0 || need.Next != "wait" && need.Next != "probe" && need.Next != "after" {
		return Transition{}, ErrNotReady
	}
	if f.Kind != need.Next || need.Next != "wait" && t.collectSince == nil {
		return Transition{}, ErrConflict
	}
	return b.step(q, now, id, t, f, version, true)
}

// The dispatcher's reminder counters are local to one collection call.
// Keep the submission timestamp and failure history across reconnects.
func (b *Bridge) resetCollectNotices(id, session string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := b.index(id)
	if !b.head(i) || b.data.Queue[i].Phase != "sent" {
		return ErrNotReady
	}
	r := &b.data.Queue[i]
	if r.Receipt.Session != session {
		return ErrConflict
	}
	r.Prompt, r.Reminder = "", 0
	return nil
}

func (b *Backend) step(q *Bridge, now time.Time, id string, t *Turn, f Frame, version replyVersion, collect bool) (Transition, error) {
	legacy := version == replyV5
	if q == nil {
		return Transition{}, ErrNotReady
	}
	// Direct Step callers need the same target and queue-head checks as
	// callers that preview a frame before passing it to the CLI.
	if b.targets != nil {
		if _, err := b.Next(q, id, t, now); err != nil {
			return Transition{}, err
		}
	}
	p, ok := q.Progress(id)
	if !ok || t == nil || now.Before(t.notBefore) || now.Before(p.Next) {
		return Transition{}, ErrNotReady
	}
	if t.restoredRetry != "" && (p.Phase != "sending" || p.RetryID != t.restoredRetry || b.targets != nil ||
		b.isolated || b.legacySubmittedText || version != currentReply) {
		return Transition{}, ErrConflict
	}
	if f.Kind == "open" {
		return b.start(q, id, t, p, f, legacy)
	}
	state := b.bindings[t.receipt.Session]
	if state == nil || state != t.binding || t.receipt.ID != id || f.Kind != t.phase || f.Mode != "" || len(f.Envelope) == 0 {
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
	if t.restoredRetry != "" {
		if kind == "read" && v.Why == "" && v.Handle != t.handle ||
			kind == "send" && ((v.Why == "" || v.RequestID != "") && v.RequestID != t.restoredRetry ||
				v.Retry != "" && v.Retry != t.restoredRetry) {
			return Transition{}, ErrConflict
		}
	}
	if v.Handle != "" && kind == "read" && v.Handle != t.handle && (!legacy || v.Why == "") {
		return Transition{}, ErrConflict
	}
	if collect && t.collectSince == nil {
		if err := q.resetCollectNotices(id, t.receipt.Session); err != nil {
			return Transition{}, err
		}
		start := now
		t.collectSince = &start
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
			if !legacy && f.Kind == "before" && t.mode == "attach" && !t.startup.refreshed && p.RetryID == "" {
				t.startup.refreshed = true
				return t.next("list"), nil
			}
		}
		return t.fail(q, now, v.Why, v.Retry)
	}
	switch f.Kind {
	case "list", "relist":
		return b.listed(t, q, now, state, v.Terminals, p.RetryID, legacy)
	case "create":
		if b.isolated {
			// Do not adopt a pane by title on relist, or rerun create
			// when a CLI returns no proof that it created a new pane.
			next, err := b.accept(t, state, v.Handle, now, true, legacy)
			if err != nil {
				return t.fail(q, now, "launch-failed", "")
			}
			return next, nil
		}
		if v.Handle == "" {
			return t.next("relist"), nil
		}
		return b.accept(t, state, v.Handle, now, true, legacy)
	case "before":
		if p.RetryID == "" && !ScreenLooksLikeAgent(t.screenAgent(), v.Lines) {
			if !legacy {
				return t.observeStartup(q, now, v.Lines)
			}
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
		t.restoredRetry = ""
		// backend.py records the string sent to the assistant as before.text.
		// The queue retains its original receipt for retries and deduplication.
		if version == currentReply && !b.legacySubmittedText {
			t.receipt.Text = cliMessage(t.screenAgent(), t.receipt.Text)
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
			if !legacy {
				state.handle = ""
			}
			return t.fail(q, now, "no-terminal", "")
		}
		if v.Idle {
			t.idleAt = now
			return t.next("after"), nil
		}
		return t.waiting(q, now, v.Blocked)
	case "after":
		if ScreenAsksHuman(v.Lines) {
			return t.waiting(q, now, "agent-interactive-prompt")
		}
		elapsed := now.Sub(t.submitted)
		if collect {
			elapsed = t.idleAt.Sub(*t.collectSince)
		} else if !legacy && !t.idleAt.IsZero() {
			elapsed = t.idleAt.Sub(t.submitted)
		}
		var key func(string) string
		if version == currentReply {
			key = f.echoKey
		}
		raw, changed := screenReply(t.baseline, v.Lines, t.receipt.Text, t.screenAgent(), key)
		text, original, withheld, ready := collectReply(raw, elapsed, version != currentReply)
		if !ready {
			t.notBefore = now.Add(3 * time.Second)
			next := t.next("wait")
			next.Delay = 3
			next.EchoChanged = changed
			return next, nil
		}
		if e := q.Complete(id, text); e != nil {
			return Transition{}, e
		}
		t.unabridged, t.withheld = original, withheld
		t.baseline = nil
		t.collectSince = nil
		next := t.next("completed")
		next.EchoChanged = changed
		return next, nil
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

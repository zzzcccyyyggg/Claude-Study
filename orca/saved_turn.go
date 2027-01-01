package orca

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// SavedScreen is the "before" value held by an original queue entry.
// No process ID, access grant, or callable terminal is restored from disk.
type SavedScreen struct {
	Handle string   `json:"handle"`
	Lines  []string `json:"lines"`
	Text   string   `json:"text"`
}

// SavedRetry binds a native sending entry to the already known synthetic
// pane. It cannot grant access to an external terminal.
type SavedRetry struct {
	Handle, RequestID string
}

// ValidSavedHandle uses the same syntax as the local terminal decoder.
func ValidSavedHandle(handle string) bool { return terminalID.MatchString(handle) }

func (t *Turn) SavedRetry() (SavedRetry, bool) {
	if t == nil || t.restoredRetry == "" || t.phase != "open" || t.mode != "own" || t.binding == nil ||
		t.binding.handle != t.handle || !t.binding.owned[t.handle] || t.binding.retired[t.handle] || !t.submitted.IsZero() {
		return SavedRetry{}, false
	}
	return SavedRetry{t.handle, t.restoredRetry}, true
}

// RestoreRetry imports an unresolved receipt, never a new queue claim.
// The saved pane must be found by handle on the next list observation.
func (b *Backend) RestoreRetry(q *Bridge, fixture *Fixture, id string, turn *Turn, saved SavedRetry) error {
	if b.targets != nil || b.isolated || b.legacySubmittedText {
		return ErrConflict
	}
	if q == nil || fixture == nil || turn == nil || turn.phase != "" || turn.binding != nil ||
		!terminalID.MatchString(saved.Handle) || !validRetry(saved.RequestID) {
		return ErrInvalid
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	i := q.index(id)
	if !q.ready(i) {
		return ErrNotReady
	}
	for _, other := range q.data.Queue {
		if other.RetryID == saved.RequestID {
			return ErrConflict
		}
	}
	r := q.data.Queue[i].Receipt
	engine := turn.engine
	if engine == "" {
		engine = r.Agent
	}
	need := Transition{Next: "send", Handle: saved.Handle, Retry: saved.RequestID}
	if _, err := PlanForChat(r, need, "", "", engine); err != nil {
		return err
	}
	binding, err := b.bindSavedPane(fixture, r, saved.Handle)
	if err != nil {
		return err
	}
	*turn = Turn{receipt: r, engine: engine, binding: binding, mode: "own", phase: "open",
		handle: saved.Handle, restoredRetry: saved.RequestID}
	q.data.Queue[i].Phase = "sending"
	q.data.Queue[i].RetryID = saved.RequestID
	return nil
}

func (t *Turn) SavedScreen() (SavedScreen, bool) {
	if t == nil || t.phase != "wait" || t.mode != "own" || t.binding == nil || t.handle == "" || t.binding.handle != t.handle || t.submitted.IsZero() {
		return SavedScreen{}, false
	}
	return SavedScreen{t.handle, append([]string{}, t.baseline...), t.receipt.Text}, true
}

// ScreenInput projects the accepted text for a simulated terminal read.
// A restored prompt is already in the saved terminal's input dialect.
// Reapplying the current transformation could change an old raw echo.
func (t *Turn) ScreenInput(p Receipt, n Transition) (Receipt, string, error) {
	if t == nil || t.submitted.IsZero() || t.binding == nil || t.handle == "" || t.binding.handle != t.handle ||
		n.Handle != t.handle || n.Next != t.phase || n.Next != "wait" && n.Next != "probe" && n.Next != "after" ||
		p.ID != t.receipt.ID || p.Session != t.receipt.Session || p.route() != t.receipt.route() {
		return Receipt{}, "", ErrConflict
	}
	p.Text = t.receipt.Text
	return p, promptAnchor(p.Text), nil
}

// RestoreAccepted reconstructs an already confirmed local observation.
// It never asks the backend to launch a terminal or send an instruction.
// Only a fresh queue head can acquire a previously unused binding.
func (b *Backend) RestoreAccepted(q *Bridge, fixture *Fixture, id string, turn *Turn, before SavedScreen, sent time.Time) error {
	// A saved synthetic observation cannot establish ownership of a pane
	// on an operator-configured CLI, even if its handle and text match.
	if b.targets != nil {
		return ErrConflict
	}
	if turn == nil || fixture == nil || turn.phase != "" || turn.binding != nil || !terminalID.MatchString(before.Handle) ||
		sent.IsZero() || before.Lines == nil || len(before.Lines) > 4096 {
		return ErrInvalid
	}
	for _, line := range before.Lines {
		if !validText(line) {
			return ErrInvalid
		}
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	i := q.index(id)
	if !q.ready(i) || sent.After(q.now()) {
		return ErrNotReady
	}
	r := q.data.Queue[i].Receipt
	engine := r.Agent
	if turn.engine != "" && !b.legacySubmittedText {
		if !validChatEngine(r, turn.engine) {
			return ErrConflict
		}
		engine = turn.engine
	}
	if r.Text != before.Text && cliMessage(engine, r.Text) != before.Text {
		return ErrConflict
	}
	binding, err := b.bindSavedPane(fixture, r, before.Handle)
	if err != nil {
		return err
	}
	if !b.legacySubmittedText {
		r.Text = before.Text
	}
	*turn = Turn{receipt: r, engine: turn.engine, binding: binding, mode: "own", phase: "wait", handle: before.Handle, baseline: slices.Clone(before.Lines), submitted: sent}
	q.data.Queue[i].Phase = "sent"
	q.data.Queue[i].Sent = sent
	return nil
}

// Bind only a previously unused fixture pane. Check for conflicts with
// both accepted screens and outstanding receipts before any mutation.
func (b *Backend) bindSavedPane(fixture *Fixture, r Receipt, handle string) (*terminalBinding, error) {
	if b.bindings[r.Session] != nil {
		return nil, ErrConflict
	}
	for session, pane := range fixture.panes {
		if session == r.Session || pane.current == handle || slices.Contains(pane.remaining, handle) {
			return nil, ErrConflict
		}
	}
	for _, v := range b.bindings {
		if v.handle == handle || v.owned[handle] || v.retired[handle] {
			return nil, ErrConflict
		}
	}
	if hex, ok := strings.CutPrefix(handle, "term_fixture-"); ok {
		n, e := strconv.ParseUint(hex, 16, 63)
		if e != nil || len(hex) != 16 || n == 0 {
			return nil, ErrInvalid
		}
		fixture.serial = max(fixture.serial, n)
	}
	if fixture.panes == nil {
		fixture.panes = map[string]fixturePane{}
	}
	if b.bindings == nil {
		b.bindings = map[string]*terminalBinding{}
	}
	fixture.panes[r.Session] = fixturePane{owner: r.route(), current: handle}
	binding := &terminalBinding{handle: handle, mode: "own", owned: map[string]bool{handle: true}}
	b.bindings[r.Session] = binding
	return binding, nil
}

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
	if r.Text != before.Text && cliMessage(engine, r.Text) != before.Text || b.bindings[r.Session] != nil {
		return ErrConflict
	}
	for session, pane := range fixture.panes {
		if session == r.Session || pane.current == before.Handle || slices.Contains(pane.remaining, before.Handle) {
			return ErrConflict
		}
	}
	for _, v := range b.bindings {
		if v.handle == before.Handle || v.owned[before.Handle] || v.retired[before.Handle] {
			return ErrConflict
		}
	}
	if hex, ok := strings.CutPrefix(before.Handle, "term_fixture-"); ok {
		n, e := strconv.ParseUint(hex, 16, 63)
		if e != nil || len(hex) != 16 || n == 0 {
			return ErrInvalid
		}
		fixture.serial = max(fixture.serial, n)
	}
	if fixture.panes == nil {
		fixture.panes = map[string]fixturePane{}
	}
	if b.bindings == nil {
		b.bindings = map[string]*terminalBinding{}
	}
	fixture.panes[r.Session] = fixturePane{owner: r.route(), current: before.Handle}
	binding := &terminalBinding{handle: before.Handle, mode: "own", owned: map[string]bool{before.Handle: true}}
	b.bindings[r.Session] = binding
	if !b.legacySubmittedText {
		r.Text = before.Text
	}
	*turn = Turn{receipt: r, engine: turn.engine, binding: binding, mode: "own", phase: "wait", handle: before.Handle, baseline: slices.Clone(before.Lines), submitted: sent}
	q.data.Queue[i].Phase = "sent"
	q.data.Queue[i].Sent = sent
	return nil
}

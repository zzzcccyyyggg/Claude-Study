package orca

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
)

// PaneState is the bridge's recovery information for a single session.
// It contains no command, question, terminal transcript or model reply.
type PaneState struct {
	Serial   uint64
	Handle   string
	Previous []string
}

func (f *Fixture) PaneState(p Receipt) (PaneState, error) {
	pane, ok := f.panes[p.Session]
	if ok && pane.owner != p.route() {
		return PaneState{}, ErrConflict
	}
	return PaneState{f.serial, pane.current, slices.Clone(pane.remaining)}, nil
}

// BindCreated records only the handle accepted by the isolated runtime.
// The same sequence is used by transcript replay, which starts no terminal.
func (f *Fixture) BindCreated(p Receipt, frame Frame) error {
	state, e := f.PaneState(p)
	if e != nil || state.Handle != "" || frame.Kind != "create" {
		return ErrConflict
	}
	v := DecodeEnvelope("create", frame.Envelope)
	if v.Why != "" || v.Handle != fmt.Sprintf("term_fixture-%016x", state.Serial+1) {
		return ErrConflict
	}
	if f.panes == nil {
		f.panes = map[string]fixturePane{}
	}
	f.panes[p.Session] = fixturePane{owner: p.route(), current: v.Handle, remaining: state.Previous}
	f.serial++
	return nil
}

// TerminalRequest travels on a private pipe. Plan is data; no operating
// system command line, shell or network connection is created from it.
// The question travels only with send. Resume is a prompt anchor taken
// from an already confirmed local receipt after a process restart.
type TerminalRequest struct {
	Plan     CLIPlan
	Engine   string
	Worktree string
	Route    Receipt
	Need     Transition
	State    PaneState
	Observe  AssistantInput
	Resume   string
}

type TerminalStats struct {
	Calls     int `json:"calls"`
	Sends     int `json:"submissions"`
	Recovered int `json:"recovered"`
}

type submission struct {
	request, retry, handle, anchor string
	owner                          route
	digest                         [32]byte
}

// A worker belongs to one workspace. Within that workspace each session
// retains its own selector and route, even between submitted turns.
type offlineBinding struct {
	owner                     route
	worktree, current, engine string
}

type OfflineTerminals struct {
	workspace string
	bindings  map[string]offlineBinding
	handles   map[string]string
	sent      map[string]submission
	stats     TerminalStats
}

func (r *OfflineTerminals) Stats() TerminalStats { return r.stats }

// The renderer only uses the first non-blank 40-character echo. Never
// retain the rest of an accepted question in a terminal's state.
func promptAnchor(s string) string {
	for line := range strings.SplitSeq(s, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		chars := []rune(screenFold(line))
		if len(chars) > 0 {
			return string(chars[:min(40, len(chars))])
		}
		break
	}
	return " "
}

func (f *Fixture) PrepareCLI(p Receipt, need Transition, command string, a AssistantInput, resume bool) (TerminalRequest, error) {
	return f.PrepareCLIAt(p, need, command, "", a, resume)
}

// PrepareCLIAt carries the binding on the private request only, including
// operations whose CLI arguments do not themselves identify a worktree.
func (f *Fixture) PrepareCLIAt(p Receipt, need Transition, command, selector string, a AssistantInput, resume bool) (TerminalRequest, error) {
	return f.PrepareChat(p, need, command, selector, p.Agent, a, resume)
}

func (f *Fixture) PrepareChat(p Receipt, need Transition, command, selector, engine string, a AssistantInput, resume bool) (TerminalRequest, error) {
	plan, e := PlanForChat(p, need, command, selector, engine)
	if e != nil || len(plan.Args) == 0 || !label(p.Session) || !label(p.ID) || a.Validate() != nil {
		return TerminalRequest{}, ErrInvalid
	}
	state, e := f.PaneState(p)
	if e != nil {
		return TerminalRequest{}, e
	}
	q := TerminalRequest{Plan: plan, Worktree: selector, Route: p, Need: need, State: state}
	if engine != p.Agent {
		q.Engine = engine
	}
	q.Route.Text = ""
	var ok bool
	if q.Observe, ok = projectObservation(need.Next, a); !ok {
		return TerminalRequest{}, ErrInvalid
	}
	if resume {
		if need.Next != "wait" && need.Next != "probe" && need.Next != "after" {
			return TerminalRequest{}, ErrConflict
		}
		q.Resume = promptAnchor(cliMessage(engine, p.Text))
	}
	return q, nil
}

func projectObservation(kind string, a AssistantInput) (out AssistantInput, ok bool) {
	switch kind {
	case "create", "list", "relist", "idle", "send":
	case "before":
		out.Startup = a.Startup
	case "wait":
		out.Wait, out.Blocked, out.Busy = a.Wait, a.Blocked, a.Busy
		if strings.TrimSpace(a.Answer) != "" {
			out.Answer = "ready"
		}
	case "probe":
		out.Wait = a.Wait
	case "after":
		out.Answer, out.Wait = a.Answer, a.Wait
	default:
		return out, false
	}
	return out, true
}

func (r *OfflineTerminals) Call(q TerminalRequest) (Frame, error) {
	p, n := q.Route, q.Need
	if observation, ok := projectObservation(n.Next, q.Observe); !ok || q.Observe != observation {
		return Frame{}, ErrInvalid
	}
	// Recover positional data from the same command shape as the original
	// CLI. Reject extra options, different selectors, or a redirected target.
	if p.Text != "" || !label(p.ID) || !label(p.Session) || p.Position != 1 || p.Duplicate ||
		(r.workspace != "" && p.Workspace != r.workspace) || q.Observe.Validate() != nil {
		return Frame{}, ErrInvalid
	}
	args := q.Plan.Args
	engine := p.Agent
	if q.Engine != "" {
		engine = q.Engine
	}
	command := engine
	switch n.Next {
	case "create":
		if len(args) < 9 || q.State.Handle != "" {
			return Frame{}, ErrConflict
		}
		command = args[8]
	case "send":
		if len(args) < 7 {
			return Frame{}, ErrInvalid
		}
		p.Text = args[6]
	case "list", "relist", "before", "idle", "wait", "probe", "after":
	default:
		return Frame{}, ErrInvalid
	}
	worktree, e := ResolveWorktree(p.Workspace, "", q.Worktree)
	if e != nil {
		return Frame{}, ErrInvalid
	}
	if bound, ok := r.bindings[p.Session]; ok {
		if bound.worktree != worktree || bound.engine != engine {
			return Frame{}, ErrInvalid
		}
		if bound.owner != p.route() || q.State.Handle != "" && bound.current != q.State.Handle {
			return Frame{}, ErrConflict
		}
	} else {
		for _, bound := range r.bindings {
			if bound.owner == p.route() {
				return Frame{}, ErrConflict
			}
		}
	}
	expected, e := PlanForChat(p, n, command, worktree, engine)
	if e != nil || !slices.Equal(expected.Args, args) || expected.TimeoutMS != q.Plan.TimeoutMS {
		return Frame{}, ErrInvalid
	}
	if q.State.Handle != "" && !terminalID.MatchString(q.State.Handle) {
		return Frame{}, ErrInvalid
	}
	for _, prev := range q.State.Previous {
		if !terminalID.MatchString(prev) || prev == q.State.Handle {
			return Frame{}, ErrInvalid
		}
		if session := r.handles[prev]; session != "" && session != p.Session {
			return Frame{}, ErrConflict
		}
	}

	sub, active := r.sent[p.Session]
	matches := active && sub.request == p.ID && sub.owner == p.route() && sub.handle == n.Handle
	reading := n.Next == "wait" || n.Next == "probe" || n.Next == "after"
	if active && (!matches || !reading && n.Next != "send") {
		return Frame{}, ErrConflict
	}
	for session, other := range r.sent {
		if session != p.Session && (other.request == p.ID || other.handle == n.Handle || other.owner == p.route()) {
			return Frame{}, ErrConflict
		}
	}
	restoring := q.Resume != ""
	if restoring {
		if !reading || active || len([]rune(q.Resume)) > 40 || !validText(q.Resume) {
			return Frame{}, ErrConflict
		}
		sub = submission{request: p.ID, retry: n.Retry, owner: p.route(), handle: n.Handle, anchor: q.Resume}
	} else if reading && !matches {
		return Frame{}, ErrConflict
	}
	if n.Next == "send" {
		digest := sha256.Sum256([]byte(p.Text))
		if active && (sub.retry != n.Retry || sub.digest != digest) {
			return Frame{}, ErrConflict
		}
		sub = submission{request: p.ID, retry: n.Retry, owner: p.route(), handle: n.Handle, anchor: promptAnchor(p.Text), digest: digest}
	}
	p.Text = "observation"
	if n.Next == "after" && sub.anchor == " " {
		p.Text = "\u200b"
	} else if n.Next == "after" {
		p.Text = sub.anchor
	}
	var render Fixture
	render.serial = q.State.Serial
	// Do not invent a physical path for a name or branch selector.
	if path, ok := strings.CutPrefix(q.Worktree, "path:"); ok {
		render.worktreePath = path
	}
	if q.State.Handle != "" || len(q.State.Previous) > 0 {
		render.panes = map[string]fixturePane{p.Session: {owner: p.route(), current: q.State.Handle, remaining: q.State.Previous}}
	}
	frame, e := render.FrameForChat(p, n, q.Observe, engine)
	if e != nil {
		return Frame{}, e
	}
	// Commit only after validating the rendered pane. A newly allocated
	// handle must not collide with a live or retired terminal, including
	// when the controller supplies a stale serial after a model change.
	current := render.panes[p.Session].current
	if session := r.handles[current]; session != "" && (session != p.Session || q.State.Handle == "") {
		return Frame{}, ErrConflict
	}
	if r.bindings == nil {
		r.bindings = make(map[string]offlineBinding)
		r.handles = make(map[string]string)
	}
	r.workspace = p.Workspace
	r.bindings[p.Session] = offlineBinding{owner: p.route(), engine: engine, worktree: worktree, current: current}
	if current != "" {
		r.handles[current] = p.Session
	}
	for _, previous := range q.State.Previous {
		r.handles[previous] = p.Session
	}
	r.stats.Calls++
	if n.Next == "send" && !active || restoring {
		if r.sent == nil {
			r.sent = make(map[string]submission)
		}
		r.sent[p.Session] = sub
		if restoring || n.Retry != "" {
			// A fixed receipt replay recovers the first accepted send.
			r.stats.Recovered++
		} else {
			r.stats.Sends++
		}
	}
	return frame, nil
}
func (r *OfflineTerminals) Release(session, id string) bool {
	if sub, ok := r.sent[session]; ok && sub.request == id {
		delete(r.sent, session)
		return true
	}
	return false
}

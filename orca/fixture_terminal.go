package orca

// TerminalStatus summarizes the last accepted observation. It carries no
// prompt, terminal handle or screen. Acknowledging an interrupt does not
// establish idleness or cancel a request already submitted to an assistant.
type TerminalStatus struct {
	Session string
	State   string
	Live    bool
}

type terminalView struct {
	owner   route
	binding *terminalBinding
	handle  string
	state   string
}

// ObserveTerminal follows a successful Backend.Step, including the manually
// supplied frame path. Remember facts only for that exact session binding.
func (f *Fixture) ObserveTerminal(b *Backend, t *Turn, kind string, next Transition) {
	if kind == "open" || t == nil || t.binding == nil || t.binding != b.bindings[t.receipt.Session] {
		return
	}
	session := t.receipt.Session
	if kind == "wait" && next.Reason == "no-terminal" {
		if pane := f.panes[session]; pane.current != "" && pane.current == t.handle && pane.owner == t.receipt.route() {
			pane.current = ""
			f.panes[session] = pane
		}
	}
	v := f.views[session]
	if v.binding != t.binding || v.handle != t.binding.handle || v.owner != t.receipt.route() {
		v = terminalView{owner: t.receipt.route(), binding: t.binding, handle: t.binding.handle, state: "unknown"}
	}
	switch {
	case next.Reason == "unreachable" || next.Next == "probe":
		v.state, v.handle = "unknown", ""
	case next.Reason == "no-terminal" || next.Reason == "launch-failed" || next.Next == "create" || next.Next == "relist" || v.handle == "":
		v.state, v.handle = "down", ""
	case next.Next == "completed" || next.Next == "after" || kind == "idle" && next.Next == "send":
		v.state = "idle"
	case next.Next == "wait" || next.Reason == "busy" || next.Reason == "blocked":
		v.state = "busy"
	case next.Next == "failed":
		v.state = "unknown"
	}
	if f.views == nil {
		f.views = make(map[string]terminalView)
	}
	f.views[session] = v
}

// Terminal is a read-only lookup. Never call EnsureSession, adopt a pane
// by title, or reuse a handle observed before a revocation or replacement.
func (f *Fixture) Terminal(b *Backend, q *Bridge, workspace, sender, agent string) TerminalStatus {
	r := route{workspace, sender, agent}
	q.mu.Lock()
	defer q.mu.Unlock()
	id := q.session(r)
	out := TerminalStatus{Session: id, State: "down"}
	if q.data.Blocked[workspace] {
		out.State = "unknown"
		return out
	}
	v, ok := f.views[id]
	if !ok || id == "" || v.owner != r || v.binding == nil || b.bindings[id] != v.binding {
		return out
	}
	if v.handle == "" {
		out.State = v.state
		return out
	}
	s := v.binding
	if s.handle != v.handle || s.retired[v.handle] || s.mode == "own" && (s.replace || !s.owned[v.handle]) {
		return out
	}
	out.State, out.Live = v.state, true
	return out
}

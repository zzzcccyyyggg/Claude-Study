package main

import (
	"strings"

	"wscompute/orca"
	"wscompute/wxbridge"
)

// A turn keeps the logical queue name and the screen dialect separate.
// Bind custom routes at admission, before the first terminal observation.
func (z *zoneSession) pinChat(t *zoneTurn) *terminalTree {
	x := z.loop.connection
	if x == nil || !x.active.Ready || t.thread != "ext-"+t.agent {
		return nil
	}
	spec, ok := x.active.Targets.Chat(t.agent)
	if !ok || spec.Mode == "own" && spec.Engine == t.agent {
		return nil
	}
	p := terminalTree{agent: t.agent, thread: t.thread, engine: spec.Engine}
	p.selector, _ = x.active.Targets.Select(t.agent, t.thread)
	if spec.Mode == "attach" {
		p.attach = spec.Terminal
	}
	return &p
}

func (t terminalTree) sameTarget(v wxbridge.Connection) bool {
	if t.thread != "ext-"+t.agent {
		return true
	}
	spec, ok := v.Targets.Chat(t.agent)
	if !ok || t.engine != "" && spec.Engine != t.engine {
		return false
	}
	if spec.Mode == "attach" {
		return t.attach == spec.Terminal
	}
	return t.attach == ""
}

// Switching an idle, already owned fixture to attach mode can keep its
// existing worktree. No cross-session transfer of a pane is permitted.
func (t terminalTree) keepForAttach(v wxbridge.Connection) bool {
	if t.thread != "ext-"+t.agent {
		return false
	}
	s, ok := v.Targets.Chat(t.agent)
	if !ok || s.Mode != "attach" || s.Engine != t.engine || t.attach != "" && s.Terminal != t.attach {
		return false
	}
	tree, e := v.Targets.Select(t.agent, t.thread)
	return e != nil || tree == t.selector
}

// The candidate set comes only from local panes that have been observed
// live. The configured fragment is case insensitive, but both the owner
// and the session of the unique hit must still match this request.
func (z *zoneSession) chatPane(t *zoneTurn) bool {
	p := t.chat
	if p == nil || p.attach == "" {
		return false
	}
	want := strings.ToLower(p.attach)
	matched := false
	for id, tree := range z.terminalTrees {
		if !strings.Contains(strings.ToLower(tree.thread), want) {
			continue
		}
		status := z.fixture.Terminal(&z.backend, z.queue, z.work, tree.thread, tree.agent)
		if !status.Live || status.Session != id {
			continue
		}
		if id != t.session || z.terminalOwners[id] != t.peer || p.engine != tree.engine ||
			p.selector != "" && p.selector != tree.selector || matched {
			return false
		}
		matched = true
	}
	return matched
}

func (z *zoneSession) chatHandle(t *zoneTurn, handle string) bool {
	if z.backend.OwnedHandle(t.session) == handle {
		return true
	}
	if !t.synthetic || t.chat == nil || t.chat.attach == "" || !z.backend.RetainedPane(t.session, handle) {
		return false
	}
	s := z.fixture.Terminal(&z.backend, z.queue, t.work, t.thread, t.agent)
	return s.Live && s.Session == t.session
}

func (z *zoneSession) prepareChatFrame(t *zoneTurn, f orca.Frame) orca.Frame {
	if t.chat == nil || t.chat.attach == "" {
		return f
	}
	switch f.Kind {
	case "open":
		f.Mode = "attach"
	case "list":
		// The worker lists only the current session. Suppress its row if
		// a broader title search was ambiguous or returned a foreign hit.
		if !z.chatPane(t) {
			f.Envelope = []byte(`{"ok":true,"result":{"terminals":[]}}`)
		}
	}
	return f
}

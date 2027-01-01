package main

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"wscompute/orca"
)

// A terminal observation is addressed to the original queue head, not the
// currently visible chat. A handle may span several requests on one thread.
type bridgeCollection struct {
	ID     string `json:"id"`
	Thread string `json:"thread"`
	Handle string `json:"handle"`
	Origin string `json:"origin,omitempty"`
	assistantInput
}

func collectionLabel(s string) bool {
	return s != "" && len(s) <= 256 && strings.TrimSpace(s) == s &&
		utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Validate the entire batch before the clock, intake and delivery advance.
// Valid observations can still be late. Match those only at dispatch time.
func (t *bridgeTickInput) collections() (map[string]*bridgeCollection, error) {
	if t.Collect == nil {
		return nil, nil
	}
	if !t.Dispatch || len(t.Collect) == 0 {
		return nil, errNoTurn
	}
	byID := make(map[string]*bridgeCollection, len(t.Collect))
	for i := range t.Collect {
		v := &t.Collect[i]
		if !collectionLabel(v.ID) || !collectionLabel(v.Thread) || !collectionLabel(v.Handle) ||
			byID[v.ID] != nil || (v.Origin != "" && !collectionLabel(v.Origin)) || v.Startup != "" || v.Validate() != nil ||
			(v.UseResult && v.AssistantInput != (orca.AssistantInput{})) || v.assistantInput == (assistantInput{}) ||
			v.Answer != "" && strings.TrimSpace(v.Answer) == "" {
			return nil, errNoTurn
		}
		byID[v.ID] = v
	}
	return byID, nil
}

// Queue numbers restart on native import. An original and a later
// request may then have the very same ID, thread and terminal. The
// import marker is an identity check only; it grants no permissions.
func (z *zoneSession) collectionOrigin(p orca.Receipt, t *zoneTurn) string {
	if z.collectSource == "" {
		return ""
	}
	return digestFile(nativeJSON([]string{z.collectSource, z.comm, p.Workspace, p.ID,
		t.nativeID, t.peer, t.member, p.Agent, p.Text}))
}

// The original dispatcher closes the turn before writing any reply and
// removes the sent request afterwards. Both a previous answer and this
// one can have the same recipient and target. Count possible text rows
// without reading their contents, linking them, or advancing either queue.
func (z *zoneSession) reviewCollections() row {
	items := []row{}
	for _, p := range z.queue.Pending() {
		t := z.turns[p.ID]
		if p.Position != 1 || !z.canObserve(t) || !t.synthetic || t.manualBackend || t.nativeID == "" || t.dispatch.sent.IsZero() {
			continue
		}
		state, ok := z.queue.Progress(p.ID)
		if !ok || state.Phase != "sent" || !z.activity.LastTurnClosed(t.peer, t.thread, t.dispatch.sent) {
			continue
		}
		count := 0
		for _, n := range z.dispatch.notes {
			if n.nativeID != "" && n.request == "" && !n.unaddressed && !n.unverifiedGroupSender &&
				n.peer == t.peer && n.to == t.peer && n.member == t.member && n.agent == t.agent && n.thread == t.thread &&
				(n.kind == "notice" || n.kind == "answer") && !n.needsFiles && n.partial == nil {
				count++
			}
		}
		items = append(items, row{"id": p.ID, "thread": p.Sender, "agent": p.Agent, "reason": "possible-repeat", "same_route_rows": count})
	}
	return row{"action": "assistant-status", "mode": "review", "items": items}
}

func (z *zoneSession) collectHead(p orca.Receipt, t *zoneTurn, v *bridgeCollection) (row, error) {
	if !t.synthetic || t.manualBackend || v.Thread != p.Sender || v.ID != p.ID || t.session != p.Session {
		return nil, errNoTurn
	}
	// Next checks the queue's sent phase, terminal binding and both timers.
	need, err := z.backend.Next(z.queue, p.ID, &t.terminal, z.now)
	if err != nil || need.Next != "wait" || need.Delay != 0 || need.Handle != v.Handle || v.Origin != z.collectionOrigin(p, t) {
		return nil, errNoTurn
	}
	spec, err := v.assistantInput.resolve(t)
	if err != nil {
		return nil, err
	}
	out, err := z.assist(p, t, spec, true)
	if err == nil && out["next"] == "failed" && out["reason"] == "no-terminal" {
		z.collectionExit(t, p.Text)
	}
	return out, err
}

// One blocked collection notifies the owner of the terminal. On exit a
// group gets a short failure and only the administrator gets the detail.
func (z *zoneSession) collectionExit(t *zoneTurn, question string) {
	z.dispatchFailure(t, "no-terminal", question, true)
}

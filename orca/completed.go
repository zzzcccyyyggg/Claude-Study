package orca

import "strings"

// RestoreCompleted rehydrates an undelivered answer after the request has
// already left the queue. It neither submits work nor consumes the next
// request for the same session.
func (b *Bridge) RestoreCompleted(workspace, sender, agent, text string) (Reply, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := route{workspace, sender, agent}
	if !r.valid() || !validText(text) || strings.TrimSpace(text) == "" {
		return Reply{}, ErrInvalid
	}
	if b.data.Blocked[workspace] {
		return Reply{}, ErrUnavailable
	}
	session := b.ensureSession(r)
	request := b.next("req-")
	out := Reply{ID: b.next("out-"), RequestID: request, Workspace: workspace, Sender: sender, Agent: agent, Session: session, Text: text, Kind: "answer"}
	b.data.Outbox = append(b.data.Outbox, out)
	return out, nil
}

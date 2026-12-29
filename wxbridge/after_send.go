package wxbridge

// ChatPeer is the scheduler-visible state of one roster entry. Baseline
// distinguishes a visited but empty chat from one never observed.
type ChatPeer struct {
	Name, Agent              string
	Group, Baseline, Waiting bool
}

func (b *Bridge) ChatState() []ChatPeer {
	b.mu.Lock()
	defer b.mu.Unlock()
	peers := make([]ChatPeer, 0, len(b.routes))
	for _, p := range b.routes {
		peers = append(peers, ChatPeer{Name: p.name, Agent: p.current, Group: p.group(), Baseline: p.screen != nil, Waiting: p.batch != nil})
	}
	return peers
}

// ExactPeer never treats the unqualified title of a group as its header.
func (b *Bridge) ExactPeer(title string, group bool) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.selected(title)
	if p == nil || p.group() != group {
		return ""
	}
	return p.name
}

// CommitAfterSend accepts the caller's already confirmed active peer.
// Group rows must contain the bubble body with any sender label split
// out by the screen reader. Leave incoming rows for normal observation.
func (b *Bridge) CommitAfterSend(peer string, view []ChatRow) bool {
	if peer == "" || len(view) == 0 || !validChatRows(view) {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.routes {
		if p.name != peer {
			continue
		}
		rows := chatHistory(view)
		how, cut := align(p.screen, rows, b.comparison.historyMatch())
		if how != "overlap" {
			return false
		}
		for _, row := range rows[cut:] {
			if row.side != "R" {
				return false
			}
		}
		history := append(p.screen, rows[cut:]...)
		if len(history) > 50 {
			history = append([]bubble(nil), history[len(history)-50:]...)
		}
		p.screen = history
		return true
	}
	return false
}

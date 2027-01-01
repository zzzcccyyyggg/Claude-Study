package main

import (
	"slices"

	"wscompute/wxbridge"
)

// The original sendq entry is an ordinary private text. Only our separate
// index records whether it also needs the original group's authorization.
// It is never an instruction to create a pending slot or submit a task.
type nativeConfirmation struct {
	Kind   string `json:"kind"`
	To     string `json:"to"`
	ToSlot string `json:"to_slot"`
	Peer   string `json:"peer"`
	Slot   string `json:"slot"`
	Member string `json:"member,omitempty"`
	Agent  string `json:"agent,omitempty"`
}

func isConfirmation(kind string) bool {
	return kind == "confirm-prompt" || kind == "confirm-result" || kind == "confirm-sent"
}

func (z *zoneSession) validConfirmation(c nativeConfirmation, item nativeReply, to, peer wxbridge.PeerSlot) bool {
	if item.Kind != "" || item.Target != "" || item.Times != nil || item.Media != "" || item.Path != "" ||
		item.To == "" || item.To != c.To || to.Name != c.To || to.Group || to.Slot != c.ToSlot ||
		c.Peer == "" || peer.Name != c.Peer || peer.Slot != c.Slot ||
		!z.manager.StoredPeer(z.comm, z.work, c.To, "") {
		return false
	}
	if !peer.Group {
		if c.Peer != c.To || c.Member != "" || c.Agent != "" {
			return false
		}
		return wxbridge.MatchesConfirmation(c.Kind, item.Text, "", "")
	}
	if !to.Primary || c.To != z.wechat.PrimaryContact() || c.Member == "" || c.Agent == "" ||
		!z.chatRoutes().StoredPeer(z.comm, z.work, c.Peer, c.Member) {
		return false
	}
	record, ok := z.chatRoutes().Get(z.comm)
	if !ok {
		return false
	}
	for _, g := range record.Groups {
		if g.Name != c.Peer || g.Agent != c.Agent || g.Self == c.Member || !slices.Contains(g.Members, c.Member) {
			continue
		}
		return wxbridge.MatchesConfirmation(c.Kind, item.Text, c.Peer, c.Member)
	}
	return false
}

package main

import (
	"slices"
	"strings"

	"wscompute/wxbridge"
)

// The native drain consumes only id, to and text. Keep our authorization
// data outside sendq. Reloading a reply must never execute the command again.
type nativeTextReply struct {
	To          string     `json:"to"`
	Slot        string     `json:"slot"`
	Member      string     `json:"member,omitempty"`
	Agent       string     `json:"agent,omitempty"`
	SubjectSlot string     `json:"subject_slot,omitempty"`
	Route       replyRoute `json:"route"`
	SHA256      string     `json:"sha256"`
}

// Bind the indexed route and message together to catch accidental swaps.
// This is a consistency check only. Live grants are verified separately.
func (c nativeTextReply) digest(item nativeReply) string {
	c.SHA256 = ""
	return digestFile(nativeJSON([]any{c, item}))
}

func (z *zoneSession) nativeTextReply(meta *nativeIndex, peers map[string]wxbridge.PeerSlot, n dispatchNote, id string) (nativeReply, error) {
	if z.legacyV24 || n.kind != "reply" || n.partial != nil || n.attachment != nil || n.file != nil ||
		n.request != "" || n.needsFiles != n.reply.Files || n.peer != n.to || nativeMarks(n.marks) != nil {
		return nativeReply{}, errNative
	}
	item := nativeReply{ID: id, To: n.to, Text: n.text}
	c := nativeTextReply{To: n.to, Slot: peers[n.to].Slot, Member: n.member, Agent: n.agent, Route: *n.reply, SubjectSlot: peers[n.reply.Subject].Slot}
	c.SHA256 = c.digest(item)
	if !z.validTextReply(c, item, peers) {
		return nativeReply{}, errNative
	}
	if meta.Replies == nil {
		meta.Replies = make(map[string]nativeTextReply)
	}
	meta.Replies[id] = c
	return item, nil
}

func (z *zoneSession) validTextReply(c nativeTextReply, item nativeReply, peers map[string]wxbridge.PeerSlot) bool {
	to, ok := peers[c.To]
	if !ok || item.To == "" || item.To != c.To || c.Slot != to.Slot || item.Text == "" || item.Kind != "" ||
		item.Target != "" || item.Times != nil || item.Media != "" || item.Path != "" || c.SHA256 != c.digest(item) ||
		!z.chatRoutes().StoredPeer(z.comm, z.work, c.To, c.Member) {
		return false
	}
	rec, ok := z.chatRoutes().Get(z.comm)
	if !ok || !c.Route.allowed(rec, c.To) {
		return false
	}
	if to.Group {
		if c.Route != (replyRoute{}) || c.SubjectSlot != "" || c.Member == "" || c.Agent == "" || !strings.HasPrefix(item.Text, c.Member+"：") {
			return false
		}
		for _, g := range rec.Groups {
			if g.Name == c.To && g.Agent == c.Agent && g.Self != c.Member && slices.Contains(g.Members, c.Member) {
				return true
			}
		}
		return false
	}
	if c.Member != "" || c.Agent != "" || c.Route.Files && !z.storedFiles(c.To) {
		return false
	}
	if subject := c.Route.Subject; subject != "" {
		group, ok := peers[subject]
		return ok && group.Group && group.Slot == c.SubjectSlot && strings.HasPrefix(item.Text, "群「"+subject+"」：")
	}
	return c.SubjectSlot == ""
}

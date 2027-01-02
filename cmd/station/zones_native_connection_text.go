package main

import (
	"strings"

	"wscompute/wxbridge"
)

// These messages describe a previous connection observation. No current
// health or grant can be inferred from an imported sendq record.
type nativeConnectionText struct {
	Kind   string `json:"kind"`
	Why    string `json:"why,omitempty"`
	Resume bool   `json:"resume,omitempty"`
}

const privateConnectedText = "微信桥已经连上工作区，可以发了。没连上那段时间发的话没有转过去，要的话请重发"
const connectionTextMarker = "-offline-connection-"

func connectionTextID(id string) bool {
	return len(id) >= 24 && strings.HasPrefix(id[24:], connectionTextMarker)
}

func (z *zoneSession) connectionTextPrefix(to, slot, agent, text string, n *nativeConnectionText) string {
	return digestFile(nativeJSON([]any{z.comm, z.work, to, slot, agent, text, n}))[:24] + connectionTextMarker
}

// A newly generated slot with the same number is not evidence of the
// recipient in the original export. Require the actual saved mapping.
func checkRecoveryHintSlots(meta *nativeIndex, tree wxbridge.BridgeTree, peers []wxbridge.PeerSlot, revision uint8) bool {
	var live map[string]wxbridge.PeerSlot
	var private, groups originalSlots
	recipient := func(name string) bool {
		if live == nil {
			live = archiveSlots(peers)
			private = originalSlotOwners(tree[nativeRoot+"peers.json"])
			groups = originalSlotOwners(tree[nativeRoot+"group-slots.json"])
		}
		p := live[name]
		return revision >= 44 && !p.Group && private.owns(p) && groups.numbers[name] == 0
	}
	for _, c := range meta.Replies {
		if c.Connection != nil && !recipient(c.To) {
			return false
		}
	}
	for _, w := range meta.GroupWaiting {
		if w.Blocked != "" && (!recipient(w.To) || !live[w.To].Primary || !live[w.Peer].Group ||
			!groups.owns(live[w.Peer]) || private.numbers[w.Peer] != 0) {
			return false
		}
	}
	return true
}

func (z *zoneSession) validConnectionText(c nativeTextReply, item nativeReply, to wxbridge.PeerSlot) bool {
	n := c.Connection
	if n == nil || z.loop.blocked || to.Group || c.Member != "" || c.SubjectSlot != "" || c.Missing != "" ||
		c.Notice != nil || c.Route != (replyRoute{}) || item.Kind != "" || !z.wechat.UniquePeerSlot(c.To) ||
		!strings.HasPrefix(item.ID, z.connectionTextPrefix(c.To, c.Slot, c.Agent, item.Text, n)) {
		return false
	}
	if c.Agent != "" {
		found := false
		for _, target := range z.wechat.DispatchTargets(c.To) {
			if c.Agent == target.Agent {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	switch n.Kind {
	case "connected":
		return !n.Resume && n.Why == "" && item.Text == privateConnectedText
	case "not-ready":
		reason := wxbridge.ConnectionText(n.Why)
		if reason == "" || n.Why == "no-peers" {
			return false
		}
		if n.Resume {
			return item.Text == "已恢复。不过微信桥还没连上工作区，发的话转不过去："+reason
		}
		return item.Text == "微信桥还没连上工作区，这条没有转过去："+reason
	}
	return false
}

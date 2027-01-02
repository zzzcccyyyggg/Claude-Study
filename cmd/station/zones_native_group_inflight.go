package main

import (
	"encoding/json"
	"strconv"
	"strings"

	"wscompute/wxbridge"
)

// A bare group inflight.json has no member identity. With private chat off
// the original bridge only recorded the problem. Never construct a turn,
// make a recipient selection or use text to recover a missing sender.
func (z *zoneSession) recordGroupRestarts(route wxbridge.BridgeTree) {
	if _, indexed := route["snapshot.json"]; indexed || z.wechat.PrimaryContact() != "" {
		return
	}
	// loadNativeRoute has checked JSON keys and the live route. Slots are
	// also assigned on first use, so require an explicit, unique old binding.
	slots := originalSlotOwners(route[nativeRoot+"group-slots.json"])
	for _, peer := range z.wechat.PeerSlots() {
		if !peer.Group || !slots.owns(peer) || !z.wechat.UniquePeerSlot(peer.Name) {
			continue
		}
		if data, ok := route[peerPath(peer, "inflight.json")]; ok && wxbridge.CurrentInflightGist(z.now, data) {
			z.noteProblem("restarted")
		}
	}
}

type originalSlots struct {
	numbers map[string]uint64
	owners  map[uint64]int
}

// readSlots resolves duplicate numbers by picking the first label. That is
// insufficient evidence for revealing an existing group's preview.
func originalSlotOwners(raw []byte) originalSlots {
	var file map[string]json.RawMessage
	var slots map[string]uint64
	if json.Unmarshal(raw, &file) != nil ||
		json.Unmarshal(file["slots"], &slots) != nil {
		return originalSlots{}
	}
	owners := make(map[uint64]int)
	for _, n := range slots {
		owners[n]++
	}
	return originalSlots{slots, owners}
}

func (s originalSlots) owns(peer wxbridge.PeerSlot) bool {
	n := s.numbers[peer.Name]
	prefix := ""
	if peer.Group {
		prefix = "g"
	}
	return n > 0 && s.owners[n] == 1 && peer.Slot == prefix+strconv.FormatUint(n, 10)
}

// This determines which new seeds need the recovery behavior. Only the
// exact per-peer path and both saved tables can select a live recipient.
func rawGroupMarkers(tree wxbridge.BridgeTree) bool {
	for name := range tree {
		if strings.HasSuffix(name, "/inflight.json") && strings.Contains(name, nativeRoot+"peers/g") {
			return true
		}
	}
	return false
}

func (z *zoneSession) queueGroupRestarts(tree wxbridge.BridgeTree, peers []wxbridge.PeerSlot) {
	admin := z.wechat.PrimaryContact()
	primary := archiveSlots(peers)[admin]
	private := originalSlotOwners(tree[nativeRoot+"peers.json"])
	groups := originalSlotOwners(tree[nativeRoot+"group-slots.json"])
	rec, ok := z.chatRoutes().Get(z.comm)
	if !ok || admin == "" || !primary.Primary || primary.Group || !private.owns(primary) ||
		groups.numbers[admin] != 0 || !z.wechat.UniquePeerSlot(admin) ||
		!z.chatRoutes().StoredPeer(z.comm, z.work, admin, "") {
		return
	}
	for _, g := range peers {
		if !g.Group || !groups.owns(g) || private.numbers[g.Name] != 0 || !z.wechat.UniquePeerSlot(g.Name) {
			continue
		}
		raw, found := tree[peerPath(g, "inflight.json")]
		if !found {
			continue
		}
		link, ok := groupNoticeBinding(rec, admin, g.Name)
		to, text := z.wechat.SavedGroupRestart(z.now, g.Name, raw)
		if !ok || to != admin || text == "" {
			continue
		}
		z.noteProblem("restarted")
		z.privateGroupNotice("restarted", text, admin, link)
	}
}

// A projected notice is still subject to the original ownership checks.
// Regenerating a missing slot on first use must not revive the binding.
func checkGroupNoticeSlots(meta *nativeIndex, tree wxbridge.BridgeTree, peers []wxbridge.PeerSlot, revision uint8) bool {
	var live map[string]wxbridge.PeerSlot
	var private, groups originalSlots
	for _, c := range meta.Replies {
		if c.Route.GroupNotice == "" {
			continue
		}
		if revision < 44 {
			return false
		}
		if live == nil {
			live = archiveSlots(peers)
			private = originalSlotOwners(tree[nativeRoot+"peers.json"])
			groups = originalSlotOwners(tree[nativeRoot+"group-slots.json"])
		}
		admin, group := live[c.To], live[c.Route.Subject]
		if !admin.Primary || admin.Group || !group.Group || !private.owns(admin) || !groups.owns(group) ||
			private.numbers[group.Name] != 0 || groups.numbers[admin.Name] != 0 {
			return false
		}
	}
	return true
}

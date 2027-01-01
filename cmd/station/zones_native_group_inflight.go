package main

import (
	"encoding/json"
	"strconv"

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
	var file map[string]json.RawMessage
	var slots map[string]uint64
	if json.Unmarshal(route[nativeRoot+"group-slots.json"], &file) != nil ||
		json.Unmarshal(file["slots"], &slots) != nil {
		return
	}
	owners := make(map[uint64]int)
	for _, n := range slots {
		owners[n]++
	}
	for _, peer := range z.wechat.PeerSlots() {
		n := slots[peer.Name]
		if !peer.Group || n == 0 || owners[n] != 1 || peer.Slot != "g"+strconv.FormatUint(n, 10) ||
			!z.wechat.UniquePeerSlot(peer.Name) {
			continue
		}
		if data, ok := route[peerPath(peer, "inflight.json")]; ok && wxbridge.CurrentInflightGist(z.now, data) {
			z.noteProblem("restarted")
		}
	}
}

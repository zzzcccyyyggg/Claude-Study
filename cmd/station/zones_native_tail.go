package main

import (
	"time"
	"wscompute/wxbridge"
)

// A text receipt alone cannot establish that the last item still exists.
// Validate the live owner here. stageReply verifies the staged file and
// storeNativeFiles binds offered bytes to their original recipient.
func (z *zoneSession) pendingFileTail(t *zoneTurn, peer wxbridge.PeerSlot) bool {
	d := t.decision
	if d == nil || t.spentOffer || t.work != z.work || peer.Group || peer.Name != t.peer || t.member != "" ||
		d.Peer != t.peer || !z.storedFiles(t.peer) {
		return false
	}
	if d.Status == "queued" {
		return t.output != nil && digestFile(t.output.Data) == t.digest
	}
	if d.Status != "offered" || t.output != nil {
		return false
	}
	for _, a := range z.offers {
		age := z.now.Sub(a.at)
		if a.work == t.work && a.peer == t.peer && a.file.Name == d.Name && len(a.file.Data) == d.Size &&
			age >= 0 && age < 24*time.Hour && digestFile(a.file.Data) == t.digest {
			return true
		}
	}
	return false
}

package main

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"time"
	"wscompute/wxbridge"
)

// The returned attachment has already been handed to the caller. A
// station offer held here is only for an explicit request after a final
// failure. It must never be visible to the automatic delivery path.
type claimReceipt struct {
	retry                  *zoneOffer
	cursor                 deliveryCursor
	id, peer, name, fileID string
	at                     time.Time
}

// Move, do not copy, the one-shot source from the offered set to the
// pending receipt. A name alone is never evidence of a station source.
func (z *zoneSession) holdClaimSource(peer string, file wxbridge.Attachment) {
	if z.legacyV24 || len(z.claims) == 0 {
		return
	}
	c := &z.claims[len(z.claims)-1]
	if c.peer != peer || c.name != file.Name || !z.storedFiles(peer) {
		return
	}
	var source *zoneOffer
	for _, a := range z.offers {
		if a.work != z.work || a.peer != peer || !strings.EqualFold(a.file.Name, file.Name) {
			continue
		}
		if source != nil || a.file.Name != file.Name || !bytes.Equal(file.Data, a.file.Data) {
			return
		}
		source = &a
	}
	c.retry = source
}

// A newly published single result can reuse a collected basename. Keep
// the old receipt valid, but never resurrect the older contents over it.
func (z *zoneSession) supersedeClaimSource(name string) {
	for i := range z.claims {
		if c := &z.claims[i]; c.retry != nil && strings.EqualFold(c.name, name) {
			c.retry = nil
		}
	}
}

func (z *zoneSession) liveClaimSource(c claimReceipt) bool {
	a := c.retry
	return a != nil && a.work == z.work && a.peer == c.peer && a.file.Name == c.name &&
		!a.at.After(c.at) && z.now.Sub(a.at) < 24*time.Hour
}

// Keep the original offer timestamp, recipient, bytes and file policy.
// Never republish automatically, replace a newer file or evict a live offer.
func (z *zoneSession) restoreClaimSource(c claimReceipt) bool {
	if !z.liveClaimSource(c) || z.legacyV24 || !z.storedFiles(c.peer) ||
		z.manager.AuthorizeFiles(z.comm, z.work) != nil || !wxbridge.EligibleOutput(c.retry.file) ||
		len(z.offers) >= maxPCMembers || z.stationNameReserved(c.name, true) {
		return false
	}
	if z.outputs != nil {
		for name := range z.outputs.entries {
			if strings.EqualFold(name, c.name) {
				return false
			}
		}
	}
	z.offers = append(z.offers, *c.retry)
	return true
}

func (z *zoneSession) recordFile(peer, name, status string, incoming bool) {
	if z.fileJournals == nil {
		z.fileJournals = map[string]*wxbridge.FileJournal{}
	}
	if z.fileJournals[peer] == nil {
		z.fileJournals[peer] = new(wxbridge.FileJournal)
	}
	z.fileJournals[peer].Record(z.now, incoming, name, status)
}

// Expiry or eviction loses the ability to confirm a copy already handed
// off. The original file may have been replaced or claimed a second time.
func (z *zoneSession) retireOutputClaim(c claimReceipt) {
	if z.legacyOutput || z.outputs == nil || c.fileID == "" {
		return
	}
	e := z.outputs.entries[c.name]
	if e == nil || e.state != "queued" || e.fileID != c.fileID {
		return
	}
	e.state, e.fileID = "unsure", ""
	z.recordFile(c.peer, c.name, "unsure", false)
}

func (z *zoneSession) registerClaim(peer, name, fileID string) string {
	id := fmt.Sprintf("claim-%x-%s", z.allocation, fileID)
	if len(z.claims) >= 64 {
		z.retireOutputClaim(z.claims[0])
		z.claims = slices.Delete(z.claims, 0, 1)
	}
	z.claims = append(z.claims, claimReceipt{id: id, peer: peer, name: name, fileID: fileID, at: z.now})
	z.recordFile(peer, name, "queued", false)
	return id
}
func (z *zoneSession) confirmClaim(q zoneInput) (row, error) {
	if q.Op != "verify-delivery" || len(q.Delivery) != 1 {
		return nil, errNoTurn
	}
	for i, c := range z.claims {
		if c.id != q.ID || c.cursor.started || z.now.Sub(c.at) >= 24*time.Hour {
			continue
		}
		if !z.authorized(&zoneTurn{work: z.work, peer: c.peer}) || z.manager.AuthorizeFiles(z.comm, z.work) != nil {
			return nil, errNoTurn
		}
		if result, err := z.confirmParts(q, c.peer, nil, true); result != nil || err != nil {
			return result, err
		}
		z.claims = slices.Delete(z.claims, i, i+1)
		z.recordFile(c.peer, c.name, "sent", false)
		z.confirmOutput(c.name, c.fileID)
		z.dispatch.lastOut = z.now
		return row{"action": "ack", "id": q.ID}, nil
	}
	return nil, errNoTurn
}

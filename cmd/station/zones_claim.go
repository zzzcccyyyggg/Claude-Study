package main

import (
	"fmt"
	"slices"
	"time"
	"wscompute/wxbridge"
)

// These are acknowledgments of files already returned once by /get.
// There is deliberately no second copy of the file or redelivery path.
type claimReceipt struct {
	cursor                 deliveryCursor
	id, peer, name, fileID string
	at                     time.Time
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

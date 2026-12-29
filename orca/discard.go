package orca

import "slices"

// Discard withdraws a single request, even if its answer already awaits
// acknowledgement. A removed request remains in the bounded dedup history.
func (b *Bridge) Discard(requestID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if i := b.index(requestID); i >= 0 {
		b.retire(i)
		return true
	}
	for i, r := range b.data.Outbox {
		if r.RequestID == requestID {
			b.data.Outbox = slices.Delete(b.data.Outbox, i, i+1)
			return true
		}
	}
	return false
}

package wxbridge

import (
	"crypto/sha256"
	"slices"
)

// PlanAutomatic predicts the queue capacity needed for a file without
// changing the duplicate ledger, allocating an ID or staging the contents.
// The route owner serializes planning and the subsequent Check calls.
func (o *Outbound) PlanAutomatic(file Attachment) string {
	if !VisibleOutputName(file.Name) {
		return "held"
	}
	_, reason, confirm := checkOutput(file)
	if reason != "" {
		return "held"
	}
	stamp := fileStamp{file.Name, sha256.Sum256(file.Data)}
	o.mu.Lock()
	defer o.mu.Unlock()
	if slices.Contains(o.seen, stamp) {
		return "drop"
	}
	if confirm || !o.auto {
		return "offered"
	}
	return "queued"
}

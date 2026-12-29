package wxbridge

import "time"

// StaleStage uses the staging timestamp, not the workspace file timestamp.
// Only a worker startup checks age. Keep the exact 24-hour boundary.
func StaleStage(now, staged time.Time) bool {
	return !staged.IsZero() && now.Sub(staged) > 24*time.Hour
}

// HasStagedBatch reports whether the communication bridge still needs an
// uploaded input to release a pending batch. It never exposes names or bytes.
func (b *Bridge) HasStagedBatch() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.routes {
		if p.batch != nil {
			for _, staged := range p.batch.staged {
				if staged {
					return true
				}
			}
		}
	}
	return false
}

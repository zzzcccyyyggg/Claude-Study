package wxbridge

// Sequence is part of a local receipt namespace. Preserve it across
// transfers so that an old acknowledgment cannot match a new file.
func (o *Outbound) Sequence() uint64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.seq
}

func (o *Outbound) RestoreSequence(seq uint64) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.seq != 0 || len(o.pending) > 0 || seq > 1<<53 {
		return false
	}
	o.seq = seq
	return true
}

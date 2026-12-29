package wxbridge

// DispatchTarget describes an existing chat route. It never allocates a
// thread, changes the selection or resolves an approximate OCR candidate.
type DispatchTarget struct {
	Agent, Thread string
}

func (b *Bridge) DispatchTargets(peer string) []DispatchTarget {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.routes {
		if p.name != peer {
			continue
		}
		out := make([]DispatchTarget, 0, len(p.targets))
		for _, a := range p.targets {
			out = append(out, DispatchTarget{Agent: a, Thread: p.thread(a)})
		}
		return out
	}
	return nil
}

// PrimaryContact is empty when the bridge has no private channel.
func (b *Bridge) PrimaryContact() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.admin == nil {
		return ""
	}
	return b.admin.name
}

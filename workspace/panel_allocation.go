package workspace

// PanelWorkAllocations snapshots the choices for communication-area creation.
// The numbers are meaningful only within this Manager. They are neither IDs
// in the original state file nor grants to use an existing route.
func (m *Manager) PanelWorkAllocations() map[string]uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]uint64)
	for id, u := range m.records {
		if u.Role == Work && !u.retired() {
			out[id] = u.generation
		}
	}
	return out
}

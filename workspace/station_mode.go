package workspace

// SetStationMode changes dispatch policy without replacing the paired
// stations, their observed state, pending jobs or preferred slot.
func (m *Manager) SetStationMode(workID, mode string) error {
	if mode != "single" && mode != "multi" {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.records[workID]
	if w == nil {
		return ErrNotFound
	}
	if !m.profile.Compute || w.Role != Work || w.retired() {
		return ErrDenied
	}
	w.stations.mode = mode
	w.stations.republish(m.profile.MaxStations)
	return nil
}

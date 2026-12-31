package workspace

// SetStationLink changes only reachability. Registration, expiry, local
// preferences and all workspace grants are managed by separate operations.
// Compare the generation and update its row under the same manager lock.
func (m *Manager) SetStationLink(id string, slot int, pairID string, online bool) (changed bool, err error) {
	return m.setStationLink(id, slot, pairID, online, false)
}

func (m *Manager) SetStationLinkV33(id string, slot int, pairID string, online bool) (bool, error) {
	return m.setStationLink(id, slot, pairID, online, true)
}

func (m *Manager) setStationLink(id string, slot int, pairID string, online, legacy bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, err := m.computeUnit(id)
	if err != nil {
		return false, err
	}
	s := &u.stations
	if !s.registered(slot, pairID) {
		return false, ErrStation
	}
	r, ok := s.rows[slot]
	if !ok || online && (!m.profile.Compute || r.Expired || (s.local[slot] != nil && s.local[slot].Disconnected)) {
		return false, ErrDenied
	}
	if !legacy && online && !r.Online && slot > m.profile.MaxStations {
		return false, ErrDenied
	}
	changed := r.Online != online
	r.Online = online
	s.rows[slot] = r
	return changed, nil
}

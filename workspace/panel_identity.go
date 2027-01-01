package workspace

// PanelIdentity reads the public locale and the presence flag from the same
// allocation. A cleared locale has the default values and no recorded flag.
func (m *Manager) PanelIdentity(id string) (LocaleSummary, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	if u == nil {
		return LocaleSummary{}, false, ErrNotFound
	}
	v := u.locale.summary()
	return v, v.Configured && u.native.machineFlag, nil
}

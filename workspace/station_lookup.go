package workspace

import "slices"

// CanCollectStationJob checks a pinned, already submitted job. The desktop
// can still own a result after the operator selected another station. New
// submissions must go through RouteStation and its active-slot checks.
func (m *Manager) CanCollectStationJob(comm, work string, slot int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, err := m.authorized(comm)
	if err != nil || c.Target != work {
		return false
	}
	set := m.records[work].stations
	r, ok := set.rows[slot]
	return ok && r.Ready() && slices.Contains(set.grant, "task")
}

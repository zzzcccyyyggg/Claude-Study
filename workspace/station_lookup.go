package workspace

import "slices"

// CanCollectStationJob checks a pinned, already submitted job. The desktop
// can still own a result after the operator selected another station. New
// submissions must go through RouteStation and its active-slot checks.
func (m *Manager) CanCollectStationJob(comm, work string, slot int) bool {
	return m.canCollectTier(comm, work, slot, "task")
}

// CanCollectScriptJob pins the receipt to an active slot while permitting
// a different current selection. Only ephemeral hosts offer this tier.
func (m *Manager) CanCollectScriptJob(comm, work string, slot int) bool {
	return m.vmFiles && m.canCollectTier(comm, work, slot, "script")
}

func (m *Manager) canCollectTier(comm, work string, slot int, tier string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, err := m.authorized(comm)
	if err != nil || c.Target != work {
		return false
	}
	set := m.records[work].stations
	r, ok := set.rows[slot]
	return ok && r.Ready() && slices.Contains(set.grant, tier)
}

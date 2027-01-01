package workspace

import "slices"

// stationLimits records the policy and published maximum that reached a
// workspace. An unsuccessful write may leave these behind the installation.
// The manager still enforces the current (possibly narrower) permissions.
type stationLimits struct {
	enabled bool
	task    bool
	maximum int
}

func taskList(enabled bool) []string {
	if enabled {
		return []string{"task"}
	}
	return []string{}
}

func (s *stationSet) hasPolicy() bool {
	return !s.unmanaged && s.grant != nil
}

func (s *stationSet) installedLimits(maximum int) stationLimits {
	if s.retry != nil {
		return *s.retry
	}
	return stationLimits{!s.policyOff, slices.Contains(s.grant, "task"), maximum}
}

// A compute set writes policy without republishing the station list.
func (s *stationSet) setPolicy(tiers []string, maximum int) {
	previous := s.retry
	s.grant = tiers
	s.policyOff, s.unmanaged = false, false
	s.retry = nil
	if previous != nil && previous.maximum != maximum {
		saved := s.installedLimits(previous.maximum)
		s.retry = &saved
	}
}

// A subsequent metadata write republishes the current maximum, but a
// pending policy write still needs its own successful pass.
func (s *stationSet) republish(maximum int) {
	if s.retry == nil {
		return
	}
	saved := *s.retry
	saved.maximum = maximum
	s.retry = nil
	if saved != s.installedLimits(maximum) {
		s.retry = &saved
	}
}

func (m *Manager) HostProfile() HostProfile {
	m.mu.RLock()
	defer m.mu.RUnlock()
	f := m.profile
	f.Comm, f.Private, f.Group = m.features.Comm, m.features.Private, m.features.Group
	return f
}

// HostRefreshPending reports outstanding writes on workspaces that can
// still participate in the next compatibility pass.
func (m *Manager) HostRefreshPending() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, u := range m.records {
		if u.Role == Work && !u.retired() && u.stations.retry != nil {
			return true
		}
	}
	return false
}

// RefreshHostProfile applies an already parsed fixed-task installation.
// Validate every failure target before changing the host or any workspace.
// Count workspaces, even when both policy and publication changed.
func (m *Manager) RefreshHostProfile(f HostProfile, failed []string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vmFiles {
		return 0, ErrDenied
	}
	if !f.CommValid && f.Comm || !f.ComputeValid && f.Compute || f.Comm != (f.Private || f.Group) ||
		f.MaxStations < 1 || f.MaxStations > ComputeMaxStations || len(failed) > len(m.records) || f.resources != m.profile.resources {
		return 0, ErrInvalid
	}
	blocked := make(map[string]bool, len(failed))
	for _, id := range failed {
		u := m.records[id]
		if u == nil || u.Role != Work || u.retired() || blocked[id] {
			return 0, ErrInvalid
		}
		blocked[id] = true
	}
	changed := 0
	for id, u := range m.records {
		s := &u.stations
		if u.Role != Work || u.retired() || !s.hasPolicy() {
			continue
		}
		old := s.installedLimits(m.profile.MaxStations)
		// Never infer a grant from the installation. Intersect the last
		// effective grant on every pass, even if an earlier write failed.
		if !f.Compute || !m.profile.Compute || s.policyOff {
			s.grant = []string{}
		}
		s.policyOff = !f.Compute
		s.retry = nil
		if old == s.installedLimits(f.MaxStations) {
			continue
		}
		if blocked[id] {
			s.retry = &old
		} else {
			changed++
		}
	}
	m.profile = f
	m.features = Features{Comm: f.Comm, Private: f.Private, Group: f.Group}
	return changed, nil
}

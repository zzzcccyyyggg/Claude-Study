package workspace

import (
	"encoding/json"
	"slices"
	"time"
	"wscompute/station"
)

// The host is the simulated computer, distinct from the host running the
// workspace. Keep its shape stable for storage, replay and cold imports.
func desktopHost() station.HostFacts {
	return station.HostFacts{CPUCount: 8, MemoryMB: 4096}
}

// A paired desktop owns its preferences. Neither an observation of its
// workload nor a reply from the assistant may change them.
type DesktopStation struct {
	ID          string            `json:"id"`
	Slot        int               `json:"slot"`
	Label       string            `json:"label"`
	Configured  bool              `json:"configured"`
	Expired     bool              `json:"expired"`
	Host        station.HostFacts `json:"host"`
	Supported   []string          `json:"supported"`
	Settings    station.Settings  `json:"settings"`
	Status      station.Status    `json:"status"`
	MaxJobs     int               `json:"jobs_max"`
	MaxMemoryMB int               `json:"memory_max_mb"`
}

func (s *stationSet) permitted(slot int, tier string) bool {
	if !slices.Contains(s.grant, tier) {
		return false
	}
	p := s.local[slot]
	return p == nil || !p.Paused && !p.Disconnected && slices.Contains(p.Tiers, tier)
}
func (s *stationSet) activeTiers(slot int) []string {
	if s.local[slot] == nil {
		return slices.Clone(s.grant)
	}
	out := []string{}
	for _, tier := range s.grant {
		if s.permitted(slot, tier) {
			out = append(out, tier)
		}
	}
	return out
}
func (m *Manager) desktopLocked(work string, slot int) (DesktopStation, error) {
	u, e := m.computeUnit(work)
	if e != nil {
		return DesktopStation{}, e
	}
	row, ok := u.stations.rows[slot]
	if !ok || slot < 1 || slot > 3 || !m.profile.Compute {
		return DesktopStation{}, ErrStation
	}
	host := desktopHost()
	supported := m.stationTiers()
	selected := u.stations.local[slot]
	cfg := station.DefaultPreferences(host, supported)
	cfg.Paused = row.Paused
	if selected != nil {
		cfg = *selected
		cfg.Tiers = slices.Clone(cfg.Tiers)
	} else if m.vmFiles {
		// Pre-existing optional guests were admitted with all supported modes
		// locally enabled. Retain their choice until the operator changes it.
		cfg.Tiers = slices.Clone(supported)
	}
	st := station.Status{Paired: true, Online: row.Online}
	if row.Online && !row.Expired {
		st.Allowed = slices.Clone(u.stations.grant)
	}
	st = cfg.PreferenceStatus(st, supported)
	hi := (station.Settings{MaxJobs: 16, MemoryMB: 1 << 30}).Limits(host.MemoryMB, host.CPUCount)
	return DesktopStation{ID: work, Slot: slot, Label: row.Label, Configured: selected != nil, Expired: row.Expired, Host: host, Supported: supported,
		Settings: cfg, Status: st, MaxJobs: hi.MaxJobs, MaxMemoryMB: hi.MemoryMB}, nil
}

func (m *Manager) DesktopStation(work string, slot int) (DesktopStation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.desktopLocked(work, slot)
}

// UpdateDesktop changes only a paired owner's local settings. A connection
// request cannot attest online status. Only a subsequent station inventory
// can confirm the new connection. Empty Tiers remains an explicit refusal.
func (m *Manager) UpdateDesktop(work string, slot int, operation string, raw []byte, now time.Time) (DesktopStation, error) {
	return m.UpdateDesktopIfCurrent(work, slot, operation, raw, now, nil)
}

// UpdateDesktopIfCurrent compares the optional panel precondition under the
// same lock as the owner change. Legacy and replay requests have no guard.
func (m *Manager) UpdateDesktopIfCurrent(work string, slot int, operation string, raw []byte, now time.Time, expected *PanelStationEdit) (DesktopStation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, err := m.desktopLocked(work, slot)
	if expected != nil && (err != nil || !expected.Same(m.panelStationLocked(old))) {
		return DesktopStation{}, ErrStaleStation
	}
	if err != nil {
		return DesktopStation{}, err
	}
	next := old.Settings
	online := old.Status.Online
	switch operation {
	case "settings":
		next, err = next.SavePreferences(raw, old.Host, old.Supported)
	case "connection":
		var off bool
		keys, e := requestFields(raw, map[string]any{"disconnected": &off})
		if e != nil || len(keys) != 1 || !keys["disconnected"] {
			return DesktopStation{}, ErrInvalid
		}
		if next.Disconnected == off {
			m.records[work].panelEdits.slot[slot]++
			return old, nil
		}
		var state station.Status
		next, state, err = next.SetConnection(off, old.Status, now)
		online = state.Online
	default:
		return DesktopStation{}, ErrInvalid
	}
	if err != nil {
		return DesktopStation{}, ErrInvalid
	}
	s := &m.records[work].stations
	r := s.rows[slot]
	r.Online, r.Paused = online, next.Paused
	s.rows[slot] = r
	s.local[slot] = &next
	m.records[work].panelEdits.slot[slot]++
	return m.desktopLocked(work, slot)
}

// This optional field is confined to the local fixture, never to the
// original admin registry, published slot list or server authorizations.
func (s *stationSet) localSettings(slot int) json.RawMessage {
	if s.local[slot] == nil {
		return nil
	}
	raw, _ := json.Marshal(s.local[slot])
	return raw
}
func (s *stationSet) loadSettings(r Station, raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	v, e := station.ParsePreferences(raw, desktopHost(), []string{"task"})
	if e != nil || r.Paused != v.Paused || r.Online && v.Disconnected {
		return false
	}
	// An imported local extension came from this host profile. Reject an
	// incompatible tier or clamped limit instead of silently changing it.
	var expected station.Settings
	if json.Unmarshal(raw, &expected) != nil || !slices.Equal(v.Tiers, expected.Tiers) ||
		expected.MemoryMB != v.MemoryMB || expected.CPUPercent != v.CPUPercent || expected.FolderGB != v.FolderGB || expected.MaxJobs != v.MaxJobs {
		return false
	}
	s.local[r.Slot] = &v
	return true
}

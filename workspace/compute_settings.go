package workspace

import (
	"slices"
	"time"
)

func (m *Manager) stationTiers() []string {
	if m.vmFiles {
		return []string{"task", "script", "native"}
	}
	return []string{"task"}
}

type ComputeSettings struct {
	ID     string   `json:"id"`
	Tiers  []string `json:"tiers"`
	Server []string `json:"server"`
}

func ParseComputeTiers(raw []byte) ([]string, error) {
	var values []string
	if len(raw) > 4096 {
		return nil, ErrInvalid
	}
	if _, e := requestFields(raw, map[string]any{"tiers": &values}); e != nil || values == nil || len(values) > 3 {
		return nil, ErrInvalid
	}
	out := []string{}
	for _, tier := range []string{"task", "script", "native"} {
		if slices.Contains(values, tier) {
			out = append(out, tier)
		}
	}
	if len(values) != len(out) {
		return nil, ErrInvalid
	}
	return out, nil
}
func ParseStationRemoval(raw []byte) (int, error) {
	if len(raw) == 0 {
		return 0, nil
	}
	var slot int
	keys, e := requestFields(raw, map[string]any{"slot": &slot})
	if len(raw) > 4096 || e != nil || keys["slot"] && (slot < 1 || slot > 3) {
		return 0, ErrInvalid
	}
	return slot, nil
}
func ParseRenewal(raw []byte) (slot, days int, err error) {
	keys, e := requestFields(raw, map[string]any{"slot": &slot, "days": &days})
	if len(raw) > 4096 || e != nil || len(keys) != 2 || slot < 1 || slot > 3 || days < 0 || days > 3650 {
		return 0, 0, ErrInvalid
	}
	return slot, days, nil
}
func (m *Manager) computeUnit(id string) (*unit, error) {
	u := m.records[id]
	if u == nil {
		return nil, ErrNotFound
	}
	if u.Role != Work || u.retired() {
		return nil, ErrDenied
	}
	return u, nil
}
func (m *Manager) SetComputeTiers(id string, raw []byte) (ComputeSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, e := m.computeUnit(id)
	if e != nil {
		return ComputeSettings{}, e
	}
	tiers, e := ParseComputeTiers(raw)
	if e != nil {
		return ComputeSettings{}, e
	}
	server := m.stationTiers()
	if !m.profile.Compute || len(tiers) > 0 && tiers[0] != "task" || slices.ContainsFunc(tiers, func(v string) bool { return !slices.Contains(server, v) }) {
		return ComputeSettings{}, ErrDenied
	}
	if !slices.Equal(u.stations.grant, tiers) {
		u.panelEdits.choice++
	}
	u.stations.setPolicy(tiers, m.profile.MaxStations)
	return ComputeSettings{id, slices.Clone(tiers), server}, nil
}

// RenewStation updates a synthetic expiry in UTC. The observation clock is
// supplied by the caller, making it reproducible across session restoration.
type Renewal struct {
	ID      string  `json:"id"`
	Slot    int     `json:"slot"`
	Expires *string `json:"expires"`
}

func (m *Manager) RenewStation(id string, raw []byte, now time.Time) (Renewal, error) {
	slot, days, e := ParseRenewal(raw)
	if e != nil {
		return Renewal{}, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u, e := m.computeUnit(id)
	if e != nil {
		return Renewal{}, e
	}
	row, ok := u.stations.rows[slot]
	if !ok || !m.profile.Compute {
		return Renewal{}, ErrDenied
	}
	out := Renewal{ID: id, Slot: slot}
	var expires time.Time
	if days > 0 {
		expires = now.UTC().Truncate(time.Second).AddDate(0, 0, days)
		text := expires.Format(time.RFC3339)
		out.Expires = &text
	}
	// An intervening finite or expired grant must retire a form even if
	// the administrator subsequently restores the old deadline.
	if row.Expired || !u.stations.expiry[slot].Equal(expires) {
		u.panelEdits.slot[slot]++
	}
	row.Expired = false
	u.stations.expiry[slot] = expires
	u.stations.rows[slot] = row
	u.stations.republish(m.profile.MaxStations)
	return out, nil
}

func (m *Manager) ExpireStations(now time.Time) { m.ExpireStationSlots(now) }

// ExpireStationSlots marks each deadline once and reports the newly expired slots.
func (m *Manager) ExpireStationSlots(now time.Time) map[string][]int {
	var changes map[string][]int
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.records {
		// Offer expiry never disconnects the paired computer or its jobs.
		for n, p := range u.stations.pending {
			if p.id != "" && !p.expired && !now.Before(p.expires) {
				u.stations.pending[n].expired = true
			}
		}
		for n, v := range u.stations.rows {
			expiry := u.stations.expiry[n]
			if !v.Expired && !expiry.IsZero() && !now.Before(expiry) {
				if changes == nil {
					changes = map[string][]int{}
				}
				changes[u.ID] = append(changes[u.ID], n)
				u.panelEdits.slot[n]++
				v.Expired = true
				u.stations.rows[n] = v
			}
		}
	}
	return changes
}

type Disconnection struct {
	ID           string `json:"id"`
	Slot         int    `json:"slot,omitempty"`
	KeysRemoved  bool   `json:"keysRemoved"`
	Disconnected bool   `json:"disconnected"`
}

func (m *Manager) DisconnectStation(id string, raw []byte) (Disconnection, error) {
	return m.disconnectStation(id, raw, false)
}

// DisconnectStationV33 reproduces an empty policy even on an untouched
// workspace when replaying older remove commands.
func (m *Manager) DisconnectStationV33(id string, raw []byte) (Disconnection, error) {
	return m.disconnectStation(id, raw, true)
}

func (m *Manager) disconnectStation(id string, raw []byte, legacy bool) (Disconnection, error) {
	slot, e := ParseStationRemoval(raw)
	if e != nil {
		return Disconnection{}, e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u, e := m.computeUnit(id)
	if e != nil {
		return Disconnection{}, e
	}
	s := &u.stations
	previous := s.current()
	out := Disconnection{ID: id, KeysRemoved: s.clearPending(slot)}
	for n, v := range s.rows {
		if slot == 0 || slot == n {
			out.KeysRemoved = true
			out.Disconnected = out.Disconnected || v.Online
			delete(s.rows, n)
			s.local[n] = nil
			s.registeredIDs[n] = ""
			s.expiry[n] = time.Time{}
		}
	}
	if previous != s.current() {
		u.panelEdits.choice++
	}
	if len(s.rows) == 0 && s.pending == [4]stationOffer{} {
		if legacy || s.hasPolicy() {
			s.grant = []string{}
		}
		if s.retry != nil {
			s.retry.task = false
		}
	} else {
		out.Slot = slot
		out.Disconnected = out.KeysRemoved
	}
	s.republish(m.profile.MaxStations)
	return out, nil
}

// Slot one is the legacy status projection regardless of operator choice.
// A vacant slot keeps its label, but never inherits the old expiry.
type ComputeSlot struct {
	TelemetryFields
	Slot      int      `json:"slot"`
	Label     string   `json:"label"`
	Paired    bool     `json:"paired"`
	Online    bool     `json:"online"`
	Waiting   bool     `json:"waiting"`
	Paused    bool     `json:"paused"`
	Expired   bool     `json:"expired"`
	Expires   *string  `json:"expires"`
	Effective []string `json:"effective"`
}
type ComputeStatus struct {
	TelemetryFields
	ID          string        `json:"id"`
	Enabled     bool          `json:"enabled"`
	Valid       bool          `json:"valid"`
	Server      []string      `json:"server"`
	Set         []string      `json:"set"`
	Station     []string      `json:"station"`
	Effective   []string      `json:"effective"`
	Paired      bool          `json:"paired"`
	Online      bool          `json:"online"`
	Waiting     bool          `json:"waiting"`
	Paused      bool          `json:"paused"`
	Mode        string        `json:"mode"`
	MaxStations int           `json:"maxStations"`
	Stations    []ComputeSlot `json:"stations"`
}

func (m *Manager) ComputeStatus(id string) (ComputeStatus, error) {
	return m.computeStatus(id, false)
}

func (m *Manager) computeStatus(id string, allSlots bool) (ComputeStatus, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, e := m.computeUnit(id)
	if e != nil {
		return ComputeStatus{}, e
	}
	s := u.stations
	out := ComputeStatus{ID: id, Enabled: m.profile.Compute, Valid: m.profile.ComputeValid, Server: m.stationTiers(), Set: append([]string{}, s.grant...), Station: []string{}, Mode: s.mode, MaxStations: m.profile.MaxStations}
	if !out.Enabled {
		out.Server = []string{}
		out.Set = []string{}
	}
	if out.Mode == "" {
		out.Mode = "single"
	}
	for i := 1; i <= 3; i++ {
		r, ok := s.rows[i]
		v := ComputeSlot{Slot: i, Label: s.labels[i], Paired: ok, Online: ok && r.Online, Paused: ok && r.Online && r.Paused, Expired: r.Expired, Effective: []string{}}
		if p := s.pending[i]; p.id != "" {
			v.Pending = p.status()
			v.Waiting = !p.expired
		}
		if ok && !s.expiry[i].IsZero() {
			text := s.expiry[i].Format(time.RFC3339)
			v.Expires = &text
		}
		if ok && r.Ready() && out.Enabled {
			v.Effective = s.activeTiers(i)
		}
		if allSlots || i <= out.MaxStations || ok || v.Waiting {
			out.Stations = append(out.Stations, v)
		}
	}
	first := out.Stations[0]
	out.Pending, out.Waiting = first.Pending, first.Waiting
	out.Paired, out.Online, out.Paused, out.Effective = first.Paired, first.Online, first.Paused, slices.Clone(first.Effective)
	if first.Online {
		out.Station = m.stationTiers()
		if p := s.local[1]; p != nil {
			out.Station = slices.Clone(p.Tiers)
		}
	}
	return out, nil
}

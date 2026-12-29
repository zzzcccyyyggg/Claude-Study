package workspace

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Each submitted row represents an already paired, simulated station.
// Choice is independent of reachability. This prevents accidental failover
// to a different computer when the selected station is offline.
type Station struct {
	Slot    int      `json:"slot"`
	Label   string   `json:"label,omitempty"`
	Online  bool     `json:"online"`
	Paused  bool     `json:"paused"`
	Expired bool     `json:"expired"`
	Jobs    []string `json:"jobs,omitempty"`
}

func (s Station) Ready() bool    { return s.Online && !s.Paused && !s.Expired }
func (s Station) clone() Station { s.Jobs = slices.Clone(s.Jobs); return s }

type stationSet struct {
	mode      string
	preferred int
	rows      map[int]Station
}

func (s stationSet) current() int {
	if _, ok := s.rows[s.preferred]; ok {
		return s.preferred
	}
	for n := 1; n <= 3; n++ {
		if _, ok := s.rows[n]; ok {
			return n
		}
	}
	return 0
}

var stationLabel = regexp.MustCompile(`^[0-9A-Za-z一-鿿][0-9A-Za-z一-鿿 _.-]*$`)

func (m *Manager) SetStations(id, mode string, stations []Station) error {
	if mode == "" {
		mode = "single"
	}
	if mode != "single" && mode != "multi" || len(stations) > 3 {
		return ErrInvalid
	}
	rows := make(map[int]Station, len(stations))
	for _, r := range stations {
		if _, dup := rows[r.Slot]; dup || r.Slot < 1 || r.Slot > 3 || utf8.RuneCountInString(r.Label) > 16 {
			return ErrInvalid
		}
		r.Label = strings.TrimSpace(r.Label)
		if r.Label != "" && !stationLabel.MatchString(r.Label) {
			return ErrInvalid
		}
		rows[r.Slot] = r.clone()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.records[id]
	if w == nil {
		return ErrNotFound
	}
	if w.Role != Work || w.retired() {
		return ErrDenied
	}
	w.stations = stationSet{mode: mode, preferred: w.stations.preferred, rows: rows}
	return nil
}

// UseStation changes the persisted choice within this manager only. In
// single mode, switching away requires all unfinished work to drain.
func (m *Manager) UseStation(workID string, slot int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.records[workID]
	if w == nil {
		return ErrNotFound
	}
	if w.Role != Work || w.State != "running" || !w.serviceLive {
		return ErrDenied
	}
	s := &w.stations
	if _, ok := s.rows[slot]; !ok {
		return ErrStation
	}
	cur := s.current()
	if s.mode == "single" && cur != slot {
		for _, job := range s.rows[cur].Jobs {
			switch job {
			case "queued", "running", "cancelling":
				return ErrState
			}
		}
	}
	s.preferred = slot
	return nil
}
func (m *Manager) selectStation(workID string, slot int) (Station, error) {
	w := m.records[workID]
	if w == nil {
		return Station{}, ErrNotFound
	}
	if w.Role != Work || w.State != "running" || !w.serviceLive {
		return Station{}, ErrDenied
	}
	s := w.stations
	cur := s.current()
	if slot == 0 {
		slot = cur
	}
	r, ok := s.rows[slot]
	if !ok || s.mode == "single" && cur != slot {
		return Station{}, ErrStation
	}
	return r.clone(), nil
}

// SelectStation resolves an explicit slot or the current station at slot 0.
// Status callers may inspect an offline row. Check Ready before dispatch.
func (m *Manager) SelectStation(workID string, slot int) (Station, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.selectStation(workID, slot)
}

// RouteStation rechecks both identities and the current grants atomically.
// The requested destination must match the communication area's allocation.
func (m *Manager) RouteStation(commID, workID string, slot int) (Station, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, e := m.authorized(commID)
	if e != nil {
		return Station{}, e
	}
	if c.Target != workID {
		return Station{}, ErrDenied
	}
	s, e := m.selectStation(c.Target, slot)
	if e != nil {
		return Station{}, e
	}
	if !s.Ready() {
		return Station{}, ErrStation
	}
	return s, nil
}

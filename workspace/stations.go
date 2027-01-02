package workspace

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
	"wscompute/station"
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
	policyOff     bool
	unmanaged     bool // published inventory imported without a policy
	retry         *stationLimits
	local         [4]*station.Settings
	grant         []string
	expiry        [4]time.Time
	pending       [4]stationOffer
	registeredIDs [4]string
	offerSerial   uint64
	labels        map[int]string
	mode          string
	preferred     int
	rows          map[int]Station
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

func parseStationLabel(value string) (string, error) {
	// The raw length limit applies before trimming outside whitespace.
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > 16 {
		return "", ErrInvalid
	}
	value = strings.TrimSpace(value)
	if value != "" && !stationLabel.MatchString(value) {
		return "", ErrInvalid
	}
	return value, nil
}

func (m *Manager) SetStations(id, mode string, stations []Station) error {
	return m.SetStationsAt(id, mode, stations, time.Time{})
}

// SetStationsAt receives a synthetic inventory, with the registration time
// needed to consume a newly occupied slot's pending offer. Refreshing an
// existing station never confirms a replacement.
func (m *Manager) SetStationsAt(id, mode string, stations []Station, now time.Time) error {
	return m.setStationsAt(id, mode, stations, now, false)
}

func (m *Manager) SetStationsAtV33(id, mode string, stations []Station, now time.Time) error {
	return m.setStationsAt(id, mode, stations, now, true)
}

func (m *Manager) setStationsAt(id, mode string, stations []Station, now time.Time, legacy bool) error {
	if mode == "" {
		mode = "single"
	}
	if mode != "single" && mode != "multi" || len(stations) > 3 {
		return ErrInvalid
	}
	rows := make(map[int]Station, len(stations))
	for _, r := range stations {
		if _, dup := rows[r.Slot]; dup || r.Slot < 1 || r.Slot > 3 {
			return ErrInvalid
		}
		label, err := parseStationLabel(r.Label)
		if err != nil {
			return err
		}
		r.Label = label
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
	if !m.profile.Compute && len(rows) > 0 {
		return ErrDenied
	}
	for slot, row := range rows {
		old, paired := w.stations.rows[slot]
		if slot > m.profile.MaxStations && (!paired || !legacy && row.Online && !old.Online) {
			return ErrDenied
		}
	}
	if err := w.stations.registerPending(rows, now); err != nil {
		return err
	}
	// A slot can keep its label across removal and re-registration. Seed
	// it from the first inventory row if no saved label was supplied.
	s := &w.stations
	previous := s.current()
	if s.labels == nil {
		s.labels = make(map[int]string)
	}
	for n, r := range rows {
		if label, ok := s.labels[n]; ok {
			r.Label = label
			rows[n] = r
		} else if r.Label != "" {
			s.labels[n] = r.Label
		}
	}
	// Only a new demo inventory gets the default. An explicit empty grant
	// survives inventory refreshes and registering a previously removed slot.
	if len(rows) > 0 && s.grant == nil {
		switch {
		case !legacy && s.offerSerial != 0:
			// Older offers did not create the empty policy. Do not
			// mistake one of these registrations for a demo inventory.
			s.grant = []string{}
		case m.vmFiles:
			// The literal verifier is an optional server capability. An explicit
			// operator grant is required, including on a fresh VM fixture.
			s.grant = []string{"task", "native"}
		default:
			s.grant = m.stationTiers()
		}
	}
	for slot := range s.rows {
		if row, ok := rows[slot]; !ok {
			s.expiry[slot] = time.Time{}
			s.local[slot] = nil
			s.registeredIDs[slot] = ""
		} else if !s.expiry[slot].IsZero() {
			row.Expired = s.rows[slot].Expired
			rows[slot] = row
		}
	}
	for slot, r := range rows {
		if old, existed := s.rows[slot]; !existed || old.Expired != r.Expired {
			w.panelEdits.slot[slot]++
		}
		if p := s.local[slot]; p != nil {
			r.Online = r.Online && !p.Disconnected
			r.Paused = p.Paused
			rows[slot] = r
		}
	}
	s.mode, s.rows = mode, rows
	if previous != s.current() {
		w.panelEdits.choice++
	}
	s.republish(m.profile.MaxStations)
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
	if !m.profile.Compute || w.Role != Work || w.State != "running" || !w.serviceLive {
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
	if cur != slot {
		w.panelEdits.choice++
	}
	s.preferred = slot
	return nil
}
func (m *Manager) selectStation(workID string, slot int) (Station, error) {
	w := m.records[workID]
	if w == nil {
		return Station{}, ErrNotFound
	}
	if !m.profile.Compute || w.Role != Work || w.State != "running" || !w.serviceLive {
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

// StationInventory reports all registered rows even in single mode. It is
// presentation data, never an alternative to RouteStation for dispatch.
func (m *Manager) StationInventory(id string) (string, []Station, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	w := m.records[id]
	if w == nil {
		return "", nil, ErrNotFound
	}
	if w.Role != Work || w.retired() {
		return "", nil, ErrDenied
	}
	out := make([]Station, 0, len(w.stations.rows))
	for n := 1; n <= 3; n++ {
		if s, ok := w.stations.rows[n]; ok {
			out = append(out, s.clone())
		}
	}
	mode := w.stations.mode
	if mode == "" {
		mode = "single"
	}
	return mode, out, nil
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
	return m.routeStation(commID, workID, slot, "task")
}

// RouteVMFiles authorizes a copy separately from running a fixed job.
func (m *Manager) RouteVMFiles(commID, workID string, slot int) (Station, error) {
	if !m.vmFiles {
		return Station{}, ErrDenied
	}
	return m.routeStation(commID, workID, slot, "native")
}

func (m *Manager) routeStation(commID, workID string, slot int, tier string) (Station, error) {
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
	if !s.Ready() || !m.records[c.Target].stations.permitted(s.Slot, tier) {
		return Station{}, ErrStation
	}
	return s, nil
}

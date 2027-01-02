package workspace

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Relative keys in the interchange bundle. None are host filesystem paths.
const (
	stationsRegistry  = "compute/registry.json"
	stationsPublished = "compute/stations.json"
	stationsPolicy    = "compute/policy.json"
	stationsLocal     = "compute/local.json"
	stationsChoice    = "pc/station"
)

type nativeStationMeta struct {
	Label   string `json:"label,omitempty"`
	Expires string `json:"expires,omitempty"`
}
type nativeStationRow struct {
	Slot    int     `json:"slot"`
	Label   string  `json:"label"`
	Expires *string `json:"expires"`
	Expired bool    `json:"expired"`
}
type nativeStationLive struct {
	Slot   int             `json:"slot"`
	Online bool            `json:"online"`
	Paused bool            `json:"paused"`
	Jobs   []string        `json:"jobs,omitempty"`
	Local  json.RawMessage `json:"localPreferences,omitempty"`
	PairID string          `json:"pairId,omitempty"`
}

// A station's display label is the only free text. Accept synthetic labels,
// not endpoint-like strings or credential fields disguised as a label.
var stationPrivateLabel = regexp.MustCompile(`(?i)([0-9]+\.){3}[0-9]+|[a-z0-9-]+\.[a-z]{2,}($|[ .])|password|passwd|secret|token|credential|api[ _.-]?key|ssh-|密钥|密码|凭据`)

func nativeStationLabel(s string) bool {
	value, err := parseStationLabel(s)
	return err == nil && s == value && !stationPrivateLabel.MatchString(s)
}

func validStationJobs(jobs []string) bool {
	if len(jobs) > 256 {
		return false
	}
	for _, v := range jobs {
		switch v {
		case "queued", "running", "cancelling", "done", "failed", "cancelled":
		default:
			return false
		}
	}
	return true
}

// NativeStations takes one coherent copy of the workspace's simulated
// inventory. It does not need a running station or a running workspace.
func (m *Manager) NativeStations(workID string) (map[string][]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	w, e := m.computeUnit(workID)
	if e != nil {
		return nil, e
	}
	// The ephemeral guest and its grants cannot migrate to a normal host.
	if m.vmFiles {
		return nil, ErrDenied
	}
	s := w.stations
	installed := s.installedLimits(m.profile.MaxStations)
	state, err := s.snapshot(installed.maximum, nil)
	if err != nil {
		return nil, err
	}
	local := []nativeStationLive{}
	for n := 1; n <= 3; n++ {
		if r, ok := s.rows[n]; ok {
			if !validStationJobs(r.Jobs) {
				return nil, ErrInvalid
			}
			local = append(local, nativeStationLive{n, r.Online, r.Paused, r.Jobs, s.localSettings(n), s.registeredIDs[n]})
		}
	}
	live := map[string]any{"v": 1, "stations": local}
	if s.offerSerial != 0 {
		live["pending"] = s.nativePending()
	}
	if s.retry != nil {
		// Preserve the failed write only in the synthetic sidecar. The
		// original policy and advertised maximum still show the old data.
		live["limitsPending"] = map[string]bool{"task": len(s.grant) > 0}
	}
	docs := map[string]any{
		stationsRegistry:  map[string]any{"mode": state.mode, "slots": state.slots},
		stationsPublished: map[string]any{"v": 1, "mode": state.mode, "max": state.maximum, "stations": state.rows},
		stationsLocal:     live,
	}
	// Nil is an untouched inventory. Explicit [] must survive re-pairing.
	if s.hasPolicy() {
		docs[stationsPolicy] = map[string]any{"server": taskList(installed.enabled), "set": taskList(installed.task)}
	}
	files := map[string][]byte{}
	for key, doc := range docs {
		raw, err := json.Marshal(doc)
		if err != nil {
			return nil, err
		}
		files[key] = append(raw, '\n')
	}
	if s.preferred != 0 {
		files[stationsChoice] = []byte(strconv.Itoa(s.preferred) + "\n")
	}
	return files, nil
}

// LoadNativeStations replaces the station set only after all supplied
// documents agree. The caller advances expiry using its own replay clock.
func (m *Manager) LoadNativeStations(workID string, files map[string][]byte) error {
	return m.loadNativeStations(workID, files, 34)
}

// LoadNativeStationsV33 preserves the installation checks used before
// per-workspace refresh failures could be retried after a host migration.
func (m *Manager) LoadNativeStationsV33(workID string, files map[string][]byte) error {
	return m.loadNativeStations(workID, files, 33)
}

// LoadNativeStationsV31 permits offers but no registered device identifiers.
func (m *Manager) LoadNativeStationsV31(workID string, files map[string][]byte) error {
	return m.loadNativeStations(workID, files, 31)
}

// LoadNativeStationsLegacy keeps pre-v31 host seeds closed to new fields.
func (m *Manager) LoadNativeStationsLegacy(workID string, files map[string][]byte) error {
	return m.loadNativeStations(workID, files, 30)
}

func (m *Manager) loadNativeStations(workID string, files map[string][]byte, revision uint8) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, e := m.computeUnit(workID)
	if e != nil {
		return e
	}
	found := false
	for key, raw := range files {
		switch key {
		case stationsChoice:
			if len(raw) > 8 || !utf8.Valid(raw) {
				return ErrInvalid
			}
		case stationsRegistry, stationsPublished, stationsPolicy, stationsLocal:
			if len(raw) > 32<<10 || !utf8.Valid(raw) || !json.Valid(raw) {
				return ErrInvalid
			}
		default:
			if strings.HasPrefix(key, "compute/") {
				return ErrInvalid
			}
			continue
		}
		found = true
	}
	if !found {
		return nil
	}
	s := stationSet{rows: map[int]Station{}, labels: map[int]string{}}
	registry, hasRegistry := files[stationsRegistry]
	published, hasPublished := files[stationsPublished]
	if !hasRegistry && !hasPublished {
		return ErrInvalid
	}
	if hasRegistry && !s.loadStationMeta(registry) {
		return ErrInvalid
	}
	limits := importedStationLimits{maximum: m.profile.MaxStations}
	if hasPublished && !s.loadStationRows(published, hasRegistry, &limits) {
		return ErrInvalid
	}
	if raw, ok := files[stationsLocal]; ok {
		if !hasPublished || !s.loadStationLive(raw, revision, &limits) {
			return ErrInvalid
		}
	}
	if raw, ok := files[stationsPolicy]; ok {
		var server, set []string
		keys, err := requestFields(raw, map[string]any{"server": &server, "set": &set})
		if err != nil || len(keys) != 2 {
			return ErrInvalid
		}
		if len(server) > 1 || len(server) == 1 && server[0] != "task" || len(set) > 1 || len(set) == 1 && (set[0] != "task" || len(server) == 0) {
			return ErrDenied
		}
		s.grant = set
		s.policyOff = revision >= 34 && len(server) == 0
	} else if len(s.rows) > 0 {
		// A published inventory is not itself a task grant.
		s.grant = []string{}
		s.unmanaged = revision >= 34
	}
	if !limits.apply(&s, m.profile, revision) {
		return ErrInvalid
	}
	if raw, ok := files[stationsChoice]; ok {
		value := strings.TrimSpace(string(raw))
		if len(value) != 1 || value[0] < '1' || value[0] > '3' {
			return ErrInvalid
		}
		s.preferred = int(value[0] - '0')
	}
	if s.offerSerial != 0 {
		for id, other := range m.records {
			if id != workID && s.conflictingOffers(&other.stations) {
				return ErrInvalid
			}
		}
		m.offerSerial = max(m.offerSerial, s.offerSerial)
	}
	w.stations = s
	// Even an identically shaped imported inventory replaces the old rows.
	w.panelEdits.choice++
	return nil
}

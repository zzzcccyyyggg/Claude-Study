package workspace

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"regexp"
	"time"
)

// StationRegistrationResult carries the separate gateway acknowledgement.
type StationRegistrationResult struct {
	V           int    `json:"v"`
	Nonce       string `json:"nonce"`
	OK          bool   `json:"ok"`
	Code        string `json:"code,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Slot is for the caller's cleanup of this specific runtime and observation.
// The original management reply does not disclose the slot.
type StationRegistration struct {
	ID          string                     `json:"id"`
	Handled     bool                       `json:"handled"`
	Paired      bool                       `json:"paired"`
	Code        string                     `json:"code,omitempty"`
	Fingerprint string                     `json:"fingerprint,omitempty"`
	Result      *StationRegistrationResult `json:"result,omitempty"`
	Slot        int                        `json:"-"`
}

// The no-request response omits "paired". A handled failure includes false.
func (s StationRegistration) MarshalJSON() ([]byte, error) {
	if !s.Handled {
		return json.Marshal(struct {
			ID      string `json:"id"`
			Handled bool   `json:"handled"`
		}{ID: s.ID})
	}
	type response StationRegistration
	return json.Marshal(response(s))
}

// StationDeviceFingerprint computes a public SSH fingerprint for three fixed
// synthetic fixtures. There is no private key, key parser or network endpoint.
func StationDeviceFingerprint(alias string) string {
	switch alias {
	case "qa-device-1", "qa-device-2", "qa-device-3":
	default:
		return ""
	}
	const algorithm = "ssh-ed25519"
	data := sha256.Sum256([]byte("offline-v1/" + alias))
	wire := binary.BigEndian.AppendUint32(nil, uint32(len(algorithm)))
	wire = append(wire, algorithm...)
	wire = binary.BigEndian.AppendUint32(wire, uint32(len(data)))
	wire = append(wire, data[:]...)
	sum := sha256.Sum256(wire)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

type registrationRequest struct {
	pairID, nonce, fingerprint string
}

var registrationPairID = regexp.MustCompile(`^[0-9a-f]{16}$`)
var registrationNonce = regexp.MustCompile(`^[0-9a-f]{32}$`)

func parseRegistration(raw []byte) (registrationRequest, error) {
	var q registrationRequest
	if len(raw) == 0 {
		return q, nil
	}
	if len(raw) > 4096 {
		return q, ErrInvalid
	}
	var v int
	var alias string
	keys, err := requestFields(raw, map[string]any{"v": &v, "pairId": &q.pairID, "nonce": &q.nonce, "pub": &alias})
	if err != nil || len(keys) != 4 || v != 1 || !registrationPairID.MatchString(q.pairID) || !registrationNonce.MatchString(q.nonce) {
		return registrationRequest{}, ErrInvalid
	}
	q.fingerprint = StationDeviceFingerprint(alias)
	if q.fingerprint == "" && alias != "qa-invalid" && alias != "qa-offer" {
		return registrationRequest{}, ErrInvalid
	}
	return q, nil
}

// ValidateStationRegistration lets journal callers reject non-fixture input
// before recording it. The same checks apply inside RegisterStation.
func ValidateStationRegistration(raw []byte) error {
	_, err := parseRegistration(raw)
	return err
}

// RegisterStation consumes one live offer under the manager lock. It takes
// the caller's simulation clock and cannot grant tiers or start a station.
func (m *Manager) RegisterStation(id string, raw []byte, now time.Time) (StationRegistration, error) {
	q, err := parseRegistration(raw)
	if err != nil {
		return StationRegistration{}, err
	}
	if len(raw) == 0 {
		return StationRegistration{ID: id}, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	slot, code := m.registerStation(id, q, now.UTC().Truncate(time.Second))
	result := &StationRegistrationResult{V: 1, Nonce: q.nonce, OK: code == "", Code: code}
	if result.OK {
		result.Fingerprint = q.fingerprint
	}
	return StationRegistration{ID: id, Handled: true, Paired: result.OK, Code: code, Fingerprint: result.Fingerprint, Result: result, Slot: slot}, nil
}

// The order here matters: retry after replacement is "used" even with an
// invalid simulated device, and lowering the installation limit can block
// a still-pending offer without consuming it.
func (m *Manager) registerStation(id string, q registrationRequest, now time.Time) (int, string) {
	u, err := m.computeUnit(id)
	if err != nil || !m.profile.Compute {
		return 0, "unavailable"
	}
	s := &u.stations
	for n, p := range s.pending {
		if p.id != q.pairID {
			continue
		}
		if n > m.profile.MaxStations {
			return 0, "unavailable"
		}
		if p.expired || !now.Before(p.expires) {
			return 0, "expired"
		}
		if q.fingerprint == "" {
			return 0, "invalid"
		}
		var deadline time.Time
		if p.stationDays != 0 {
			deadline = now.AddDate(0, 0, p.stationDays)
		}
		if now.IsZero() || now.Year() < 1 || deadline.Year() > 9999 {
			return 0, "unavailable"
		}
		if s.rows == nil {
			s.rows = make(map[int]Station)
		}
		if s.grant == nil {
			s.grant = []string{}
		}
		if s.mode == "" {
			s.mode = "single"
		}
		s.pending[n] = stationOffer{}
		previous := s.current()
		s.registeredIDs[n] = q.pairID
		s.expiry[n] = deadline
		s.local[n] = nil
		s.rows[n] = Station{Slot: n, Label: s.labels[n]}
		u.panelEdits.slot[n]++
		if previous != s.current() {
			u.panelEdits.choice++
		}
		s.republish(m.profile.MaxStations)
		return n, ""
	}
	return 0, "used"
}

func (s *stationSet) registered(slot int, pairID string) bool {
	_, paired := s.rows[slot]
	return paired && slot >= 1 && slot <= 3 && pairID != "" && s.registeredIDs[slot] == pairID
}

// RegisteredStation distinguishes the current simulated computer from a
// previous occupant. A pending offer and an inventory-only row never match.
func (m *Manager) RegisteredStation(id string, slot int, pairID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, err := m.computeUnit(id)
	return err == nil && u.stations.registered(slot, pairID)
}

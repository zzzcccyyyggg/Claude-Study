package workspace

import (
	"fmt"
	"regexp"
	"time"
	"unicode/utf8"
)

// Python's $ also matches just before one final LF.
var stationHost = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.:-]{0,251}[A-Za-z0-9])?\n?$`)

// The endpoint is a syntax check only. It is never resolved, returned or
// copied into the offer. A nil label leaves existing metadata untouched.
type stationOfferRequest struct {
	slot, days, stationDays int
	label                   *string
}

func parseStationOffer(raw []byte) (stationOfferRequest, error) {
	if len(raw) > 4096 {
		return stationOfferRequest{}, ErrInvalid
	}
	q := stationOfferRequest{slot: 1, days: 7}
	port := 22
	var host, label string
	fields, err := requestFields(raw, map[string]any{
		"host": &host, "port": &port, "days": &q.days,
		"slot": &q.slot, "stationDays": &q.stationDays, "label": &label,
	})
	if err != nil || !stationHost.MatchString(host) || port < 1 || port > 65535 ||
		q.days < 0 || q.days > 30 || q.slot < 1 || q.slot > 3 || q.stationDays < 0 ||
		q.stationDays > 3650 || utf8.RuneCountInString(label) > 16 {
		return stationOfferRequest{}, ErrInvalid
	}
	if fields["label"] {
		name, e := parseStationLabel(featureTrim(label))
		if e != nil {
			return stationOfferRequest{}, &UsageError{Code: 2, Step: "参数校验", Message: "备注只能用中文、字母、数字、空格和 ._-"}
		}
		q.label = &name
	}
	return q, nil
}

// Neither the serial nor the receipt can authenticate a client. Only the
// in-process inventory event can mark a station as paired.
type StationOfferReceipt struct {
	ID          string `json:"id"`
	User        string `json:"user"`
	Expires     string `json:"expires"`
	PairID      string `json:"pairId"`
	Slot        int    `json:"slot"`
	StationDays int    `json:"stationDays"`
	Offline     bool   `json:"offline"`
}

type stationOffer struct {
	id          string
	expires     time.Time
	stationDays int
	expired     bool
}

func (p stationOffer) status() *TelemetryPending {
	return &TelemetryPending{Expires: p.expires.Format(time.RFC3339), PairID: p.id, Expired: p.expired, StationDays: &p.stationDays}
}

// IssueStationOffer replaces only this slot's pending record. A running
// station, its selected jobs, its deadline and the server policy survive.
func (m *Manager) IssueStationOffer(id string, raw []byte, now time.Time) (StationOfferReceipt, error) {
	return m.issueStationOffer(id, raw, now, false)
}

func (m *Manager) IssueStationOfferV33(id string, raw []byte, now time.Time) (StationOfferReceipt, error) {
	return m.issueStationOffer(id, raw, now, true)
}

func (m *Manager) issueStationOffer(id string, raw []byte, now time.Time, legacy bool) (StationOfferReceipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, err := m.computeUnit(id)
	if err != nil {
		return StationOfferReceipt{}, err
	}
	if !m.profile.Compute {
		return StationOfferReceipt{}, ErrDenied
	}
	q, err := parseStationOffer(raw)
	if err != nil {
		return StationOfferReceipt{}, err
	}
	if q.slot > m.profile.MaxStations {
		return StationOfferReceipt{}, ErrDenied
	}
	now = now.UTC().Truncate(time.Second)
	expires := now.AddDate(0, 0, q.days)
	if q.days == 0 {
		expires = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	}
	if now.Year() < 1 || expires.Year() > 9999 || !expires.After(now) || m.offerSerial >= maxOfferSerial {
		return StationOfferReceipt{}, ErrInvalid
	}
	if !legacy {
		// A first pairing offer creates an empty policy. An explicit grant
		// remains independent of the pending or registered computer.
		s := &u.stations
		if s.grant == nil {
			s.grant = []string{}
		}
		s.unmanaged, s.policyOff = false, false
		s.retry = nil
	}
	m.offerSerial++
	u.stations.offerSerial = m.offerSerial
	p := stationOffer{id: fmt.Sprintf("%016x", m.offerSerial), expires: expires, stationDays: q.stationDays}
	u.stations.pending[q.slot] = p
	if q.label != nil {
		u.stations.setLabel(q.slot, *q.label)
	}
	return StationOfferReceipt{ID: id, User: id + "c", Expires: expires.Format(time.RFC3339), PairID: p.id, Slot: q.slot, StationDays: p.stationDays, Offline: true}, nil
}

type StationRevocation struct {
	ID      string `json:"id"`
	Slot    int    `json:"slot,omitempty"`
	Revoked bool   `json:"revoked"`
	Paired  bool   `json:"paired"`
}

// Revocation is permitted after the installation has been downgraded.
func (m *Manager) RevokeStationOffer(id string, raw []byte) (StationRevocation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, err := m.computeUnit(id)
	if err != nil {
		return StationRevocation{}, err
	}
	slot, err := ParseStationRemoval(raw)
	if err != nil {
		return StationRevocation{}, err
	}
	return StationRevocation{ID: id, Slot: slot, Revoked: u.stations.clearPending(slot), Paired: len(u.stations.rows) > 0}, nil
}

func (s *stationSet) clearPending(slot int) bool {
	removed := false
	for n, p := range s.pending {
		if p.id != "" && (slot == 0 || slot == n) {
			s.pending[n] = stationOffer{}
			removed = true
		}
	}
	return removed
}

// Validate all new registrations before applying any, so one expired
// slot cannot consume a different slot's live offer on a failed update.
func (s *stationSet) registerPending(rows map[int]Station, now time.Time) error {
	now = now.UTC().Truncate(time.Second)
	pending, expiry := s.pending, s.expiry
	for n := range rows {
		p := pending[n]
		if _, paired := s.rows[n]; paired || p.id == "" {
			continue
		}
		if now.IsZero() || p.expired || !now.Before(p.expires) {
			return ErrDenied
		}
		expiry[n] = time.Time{}
		if p.stationDays != 0 {
			expiry[n] = now.AddDate(0, 0, p.stationDays)
			if expiry[n].Year() > 9999 {
				return ErrInvalid
			}
		}
		pending[n] = stationOffer{}
	}
	s.pending, s.expiry = pending, expiry
	return nil
}

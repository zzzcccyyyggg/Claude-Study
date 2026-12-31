package workspace

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"
)

type StationSettings struct {
	ID     string         `json:"id"`
	Mode   string         `json:"mode"`
	Labels map[int]string `json:"labels"`
}

// A null mode leaves the current mode unchanged. A null labels field or a
// null slot value is invalid. Parse the full patch before changing any slot.
func stationPatch(raw []byte, legacy bool) (string, map[int]string, error) {
	if len(raw) > 4096 || !utf8.Valid(raw) || !json.Valid(raw) {
		return "", nil, ErrInvalid
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('{') || !decoder.More() {
		return "", nil, ErrInvalid
	}
	mode := ""
	var labels json.RawMessage
	var seenMode bool
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return "", nil, ErrInvalid
		}
		switch key {
		case "mode":
			var value *string
			if seenMode || decoder.Decode(&value) != nil {
				return "", nil, ErrInvalid
			}
			seenMode = true
			if value != nil {
				if *value != "single" && *value != "multi" {
					return "", nil, ErrInvalid
				}
				mode = *value
			}
		case "labels":
			if labels != nil || decoder.Decode(&labels) != nil {
				return "", nil, ErrInvalid
			}
		default:
			return "", nil, ErrInvalid
		}
	}
	if labels == nil {
		return mode, nil, nil
	}

	// Preserve the order of label errors in the request. The first invalid
	// value decides whether the administrator gets the character-set hint.
	decoder = json.NewDecoder(bytes.NewReader(labels))
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('{') {
		return "", nil, ErrInvalid
	}
	patch := make(map[int]string)
	for decoder.More() {
		tok, err := decoder.Token()
		key, ok := tok.(string)
		if err != nil || !ok || len(key) != 1 || key[0] < '1' || key[0] > '3' {
			return "", nil, ErrInvalid
		}
		slot := int(key[0] - '0')
		var value *string
		if _, dup := patch[slot]; dup || decoder.Decode(&value) != nil || value == nil || utf8.RuneCountInString(*value) > 16 {
			return "", nil, ErrInvalid
		}
		// The original limit applies to the untrimmed label. Legacy replay
		// used only the Go whitespace set in parseStationLabel.
		label := *value
		if !legacy {
			label = featureTrim(label)
		}
		name, err := parseStationLabel(label)
		if err != nil {
			return "", nil, &UsageError{Code: 2, Step: "参数校验", Message: "备注只能用中文、字母、数字、空格和 ._-"}
		}
		patch[slot] = name
	}
	return mode, patch, nil
}

// StationPatchError exposes administrative diagnostics without changing the
// exact ErrInvalid result expected by existing ConfigureStations callers.
func StationPatchError(raw []byte) error {
	_, _, err := stationPatch(raw, false)
	return err
}

// ConfigureStations changes dispatch mode and administrator labels in one
// operation. Naming a future slot does not register a station or select it.
func (m *Manager) ConfigureStations(id string, raw []byte) (StationSettings, error) {
	return m.configureStations(id, raw, false)
}

// ConfigureStationsLegacy preserves the original policy checks and label
// projection when replaying snapshots written before the installation check.
func (m *Manager) ConfigureStationsLegacy(id string, raw []byte) (StationSettings, error) {
	return m.configureStations(id, raw, true)
}

func (m *Manager) configureStations(id string, raw []byte, legacy bool) (StationSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.records[id]
	if w == nil {
		return StationSettings{}, ErrNotFound
	}
	if w.Role != Work || w.retired() || !legacy && !m.profile.Compute {
		return StationSettings{}, ErrDenied
	}
	mode, updates, err := stationPatch(raw, legacy)
	if err != nil {
		return StationSettings{}, ErrInvalid
	}

	s := &w.stations
	if mode != "" {
		s.mode = mode
	}
	if s.mode == "" {
		s.mode = "single"
	}
	if s.labels == nil {
		s.labels = map[int]string{}
	}
	out := StationSettings{ID: id, Mode: s.mode, Labels: map[int]string{}}
	for slot, row := range s.rows {
		// A finite expiry keeps a slot in the saved metadata even before
		// it expires and even when its administrator label is empty.
		if row.Label != "" || row.Expired || !legacy && !s.expiry[slot].IsZero() {
			out.Labels[slot] = row.Label
		}
	}
	for slot, label := range s.labels {
		out.Labels[slot] = label
	}
	for slot, label := range updates {
		// Echo the clear operation. Do not retain an empty override that
		// could hide a subsequent pairing's label.
		s.setLabel(slot, label)
		out.Labels[slot] = label
	}
	s.republish(m.profile.MaxStations)
	return out, nil
}

func (s *stationSet) setLabel(slot int, label string) {
	if label == "" {
		delete(s.labels, slot)
	} else {
		if s.labels == nil {
			s.labels = map[int]string{}
		}
		s.labels[slot] = label
	}
	if row, ok := s.rows[slot]; ok {
		row.Label = label
		s.rows[slot] = row
	}
}

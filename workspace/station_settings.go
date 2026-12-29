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
func stationPatch(raw []byte) (string, map[int]string, error) {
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

	var names [3]string
	fields, err := requestFields(labels, map[string]any{"1": &names[0], "2": &names[1], "3": &names[2]})
	if err != nil {
		return "", nil, ErrInvalid
	}
	patch := make(map[int]string, len(fields))
	for key := range fields {
		slot := int(key[0] - '0')
		name, err := parseStationLabel(names[slot-1])
		if err != nil {
			return "", nil, err
		}
		patch[slot] = name
	}
	return mode, patch, nil
}

// ConfigureStations changes dispatch mode and administrator labels in one
// operation. Naming a future slot does not register a station or select it.
func (m *Manager) ConfigureStations(id string, raw []byte) (StationSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.records[id]
	if w == nil {
		return StationSettings{}, ErrNotFound
	}
	if w.Role != Work || w.retired() {
		return StationSettings{}, ErrDenied
	}
	mode, updates, err := stationPatch(raw)
	if err != nil {
		return StationSettings{}, err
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
		if row.Label != "" || row.Expired {
			out.Labels[slot] = row.Label
		}
	}
	for slot, label := range s.labels {
		out.Labels[slot] = label
	}
	for slot, label := range updates {
		// The clear operation appears once in the reply. Do not retain an
		// empty override that could hide a subsequent pairing's label.
		if label == "" {
			delete(s.labels, slot)
		} else {
			s.labels[slot] = label
		}
		out.Labels[slot] = label
		if row, ok := s.rows[slot]; ok {
			row.Label = label
			s.rows[slot] = row
		}
	}
	return out, nil
}

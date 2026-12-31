package workspace

import (
	"bytes"
	"encoding/json"
	"strconv"
	"time"
	"unicode/utf8"
)

// StationState is an immutable pair of offline documents. Neither a registry
// nor a publication authenticates a station or grants permission to run work.
type StationState struct {
	mode       string
	maximum    int
	slots      map[int]nativeStationMeta
	rows       []nativeStationRow
	emptyLabel [4]bool
}

// ReadStationState handles a possibly damaged administrative document.
// The paired slots come from a separate synthetic observation. This forgiving
// parser must never be used in place of the strict archive importer.
func ReadStationState(raw []byte, paired []int, maximum int, now time.Time) (StationState, error) {
	if maximum < 1 || maximum > 3 || len(raw) > 32<<10 || now.UTC().Year() < 1 || now.UTC().Year() > 9999 {
		return StationState{}, ErrInvalid
	}
	var active [4]bool
	for _, n := range paired {
		if n < 1 || n > 3 {
			return StationState{}, ErrInvalid
		}
		active[n] = true
	}
	obj := telemetryObject(raw)
	mode := telemetryString(obj["mode"])
	if mode != "multi" {
		mode = "single"
	}
	parts := telemetryObject(obj["slots"])
	state := StationState{mode: mode, maximum: maximum, slots: map[int]nativeStationMeta{}, rows: []nativeStationRow{}}
	for n := 1; n <= 3; n++ {
		fields := telemetryObject(parts[strconv.Itoa(n)])
		var v nativeStationMeta
		haveLabel := false
		if text := telemetryString(fields["label"]); text != "" && utf8.RuneCountInString(text) <= 16 {
			if label, err := parseStationLabel(featureTrim(text)); err == nil {
				if !nativeStationLabel(label) {
					return StationState{}, ErrDenied
				}
				v.Label, haveLabel = label, true
			}
		}
		if stamp := telemetryString(fields["expires"]); stamp != "" {
			if _, ok := telemetryTime(stamp); ok {
				v.Expires = stamp
			}
		}
		if haveLabel || v.Expires != "" {
			state.slots[n] = v
		}
		state.emptyLabel[n] = haveLabel && v.Label == ""
	}
	for n := 1; n <= 3; n++ {
		if active[n] {
			state.addRow(n, &now, false)
		}
	}
	return state, nil
}

// With an explicit clock, recompute the projection on every publication.
// With no deadline, retain a manually expired simulation. Archive callers
// pass nil to preserve the historical snapshot and its exact byte encoding.
func (s *StationState) addRow(n int, now *time.Time, expired bool) {
	meta := s.slots[n]
	var until *string
	if meta.Expires != "" {
		until = &meta.Expires
		if now != nil {
			if deadline, ok := telemetryTime(*until); ok {
				expired = !now.Before(deadline)
			}
		}
	}
	s.rows = append(s.rows, nativeStationRow{n, meta.Label, until, expired})
}

func (s stationSet) snapshot(maximum int, now *time.Time) (StationState, error) {
	state := StationState{mode: s.mode, maximum: maximum, slots: map[int]nativeStationMeta{}, rows: []nativeStationRow{}}
	if state.mode == "" {
		state.mode = "single"
	}
	for n := 1; n <= 3; n++ {
		meta := nativeStationMeta{Label: s.labels[n]}
		if !nativeStationLabel(meta.Label) {
			return StationState{}, ErrInvalid
		}
		if !s.expiry[n].IsZero() {
			meta.Expires = s.expiry[n].UTC().Format(time.RFC3339)
			if _, ok := telemetryTime(meta.Expires); !ok {
				return StationState{}, ErrInvalid
			}
		}
		if meta.Label != "" || meta.Expires != "" {
			state.slots[n] = meta
		}
		if row, ok := s.rows[n]; ok {
			state.addRow(n, now, row.Expired)
		}
	}
	return state, nil
}

// StationState takes a coherent, time-specific projection without changing
// grants, routing, telemetry, or the stored simulation clock.
func (m *Manager) StationState(id string, now time.Time) (StationState, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	w, err := m.computeUnit(id)
	if err != nil {
		return StationState{}, err
	}
	if now.IsZero() || now.UTC().Year() < 1 || now.UTC().Year() > 9999 {
		return StationState{}, ErrInvalid
	}
	return w.stations.snapshot(w.stations.installedLimits(m.profile.MaxStations).maximum, &now)
}

// All values are bounded, validated labels, dates, integers and booleans.
// Preserve the sorted keys, separators and LF used for byte-wise change
// detection in the publisher. Labels cannot contain commas or quotes.
func stationLine(v any) []byte {
	raw, _ := json.Marshal(v)
	raw = bytes.ReplaceAll(raw, []byte(`":`), []byte(`": `))
	raw = bytes.ReplaceAll(raw, []byte(","), []byte(", "))
	return append(raw, '\n')
}

// Registry includes preassigned labels on vacant slots. A whitespace-only
// source label is present as an empty string until the next read.
func (s StationState) Registry() []byte {
	if s.mode == "" {
		return nil
	}
	slots := map[int]map[string]string{}
	for n, meta := range s.slots {
		v := map[string]string{}
		if meta.Label != "" || s.emptyLabel[n] {
			v["label"] = meta.Label
		}
		if meta.Expires != "" {
			v["expires"] = meta.Expires
		}
		slots[n] = v
	}
	return stationLine(map[string]any{"mode": s.mode, "slots": slots})
}

// Published includes every registered slot, even above a reduced maximum.
func (s StationState) Published() []byte {
	if s.mode == "" {
		return nil
	}
	rows := make([]map[string]any, 0, len(s.rows))
	for _, v := range s.rows {
		rows = append(rows, map[string]any{"slot": v.Slot, "label": v.Label, "expires": v.Expires, "expired": v.Expired})
	}
	return stationLine(map[string]any{"v": 1, "mode": s.mode, "max": s.maximum, "stations": rows})
}

const stationRunFile = "run/stations.json"

// Publish refreshes only the synthetic runtime file. A missing run
// directory, invalid group or refused write leaves the old copy intact.
func (s StationState) Publish(files *ManagedFiles, group int) (bool, error) {
	return s.store(files, group, false)
}

// Save first commits the administrative document. A subsequent publication
// failure is best effort: false, nil, with the committed registry retained.
func (s StationState) Save(files *ManagedFiles, group int) (bool, error) {
	return s.store(files, group, true)
}

func (s StationState) store(files *ManagedFiles, group int, save bool) (bool, error) {
	if files == nil || s.mode == "" {
		return false, ErrInvalid
	}
	files.mu.Lock()
	defer files.mu.Unlock()
	if save {
		dir, ok := files.entries["compute"]
		if ok && (dir.Kind != "dir" || dir.Blocked) {
			return false, ErrManagedIO
		}
		if !ok {
			if files.entries == nil {
				files.entries = map[string]ManagedEntry{}
			}
			files.entries["compute"] = ManagedEntry{Name: "compute", Kind: "dir", Mode: 0755}
		}
		if old, exists := files.entries[stationsRegistry]; exists && (old.Kind != "file" || old.Blocked) {
			return false, ErrManagedIO
		}
		files.entries[stationsRegistry] = ManagedEntry{Name: stationsRegistry, Kind: "file", Data: s.Registry(), Mode: 0644}
	}
	run := files.entries["run"]
	if run.Kind != "dir" || run.Blocked {
		return false, nil
	}
	text := s.Published()
	old, exists := files.entries[stationRunFile]
	if exists && (old.Kind != "file" || old.Blocked || !old.Unreadable && bytes.Equal(old.Data, text)) {
		return false, nil
	}
	if group <= 0 {
		return false, nil
	}
	files.entries[stationRunFile] = ManagedEntry{Name: stationRunFile, Kind: "file", Data: text, Mode: 0640, Group: group}
	return true, nil
}

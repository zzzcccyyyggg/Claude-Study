package workspace

import (
	"encoding/json"
	"time"
)

func (s *stationSet) loadStationMeta(raw []byte) bool {
	var slots json.RawMessage
	keys, e := requestFields(raw, map[string]any{"mode": &s.mode, "slots": &slots})
	if e != nil || len(keys) != 2 || (s.mode != "single" && s.mode != "multi") {
		return false
	}
	var records [4]json.RawMessage
	if _, e = requestFields(slots, map[string]any{"1": &records[1], "2": &records[2], "3": &records[3]}); e != nil {
		return false
	}
	for n, raw := range records {
		if raw == nil {
			continue
		}
		var meta nativeStationMeta
		fields, e := requestFields(raw, map[string]any{"label": &meta.Label, "expires": &meta.Expires})
		if e != nil || !nativeStationLabel(meta.Label) {
			return false
		}
		if meta.Label != "" {
			s.labels[n] = meta.Label
		}
		if fields["expires"] {
			t, ok := telemetryTime(meta.Expires)
			if !ok || t.IsZero() {
				return false
			}
			s.expiry[n] = t
		}
	}
	return true
}

type importedStationLimits struct {
	maximum     int
	retry, task bool
}

func (v importedStationLimits) apply(s *stationSet, f HostProfile, revision uint8) bool {
	if !v.retry {
		return v.maximum == f.MaxStations && (revision < 34 || !s.hasPolicy() || s.policyOff != f.Compute)
	}
	if revision < 34 || !s.hasPolicy() {
		return false
	}
	old := s.installedLimits(v.maximum)
	if v.task && (!old.task || !f.Compute) {
		return false
	}
	s.grant = taskList(v.task)
	s.policyOff = !f.Compute
	if old == s.installedLimits(f.MaxStations) {
		return false
	}
	s.retry = &old
	return true
}

func (s *stationSet) loadStationRows(raw []byte, registry bool, limits *importedStationLimits) bool {
	var version, limit int
	var mode string
	var rows []json.RawMessage
	keys, e := requestFields(raw, map[string]any{"v": &version, "mode": &mode, "max": &limit, "stations": &rows})
	if e != nil || len(keys) != 4 || version != 1 || limit < 1 || limit > ComputeMaxStations || len(rows) > 3 || (mode != "single" && mode != "multi") || registry && mode != s.mode {
		return false
	}
	limits.maximum = limit
	s.mode = mode
	for _, record := range rows {
		// Published expires is the one nullable field in these rows.
		obj, e := panelObject(record)
		if e != nil || len(obj) != 4 || obj["expires"] == nil {
			return false
		}
		n := telemetryValue[int](obj["slot"])
		label := telemetryValue[string](obj["label"])
		expired := telemetryValue[bool](obj["expired"])
		if n == nil || *n < 1 || *n > 3 || label == nil || !nativeStationLabel(*label) || expired == nil {
			return false
		}
		if _, seen := s.rows[*n]; seen {
			return false
		}
		var until time.Time
		if string(obj["expires"]) != "null" {
			value := telemetryValue[string](obj["expires"])
			if value == nil {
				return false
			}
			stamp, ok := telemetryTime(*value)
			if !ok || stamp.IsZero() {
				return false
			}
			until = stamp
		}
		if registry && (s.labels[*n] != *label || !s.expiry[*n].Equal(until)) {
			return false
		}
		if *label != "" {
			s.labels[*n] = *label
		}
		s.expiry[*n] = until
		s.rows[*n] = Station{Slot: *n, Label: *label, Expired: *expired}
	}
	return true
}

func (s *stationSet) loadStationLive(raw []byte, revision uint8, limits *importedStationLimits) bool {
	var version int
	var rows []json.RawMessage
	var pending, failed json.RawMessage
	keys, e := requestFields(raw, map[string]any{"v": &version, "stations": &rows, "pending": &pending, "limitsPending": &failed})
	if e != nil || !keys["stations"] || version != 1 || len(rows) != len(s.rows) {
		return false
	}
	if keys["pending"] && (revision < 31 || !s.loadPending(pending)) {
		return false
	}
	if keys["limitsPending"] {
		flags, err := requestFields(failed, map[string]any{"task": &limits.task})
		if revision < 34 || err != nil || !flags["task"] {
			return false
		}
		limits.retry = true
	}
	seen := map[int]bool{}
	for _, record := range rows {
		var status nativeStationLive
		fields, e := requestFields(record, map[string]any{"slot": &status.Slot, "online": &status.Online, "paused": &status.Paused, "jobs": &status.Jobs, "localPreferences": &status.Local, "pairId": &status.PairID})
		row, known := s.rows[status.Slot]
		if e != nil || !known || seen[status.Slot] || !fields["online"] || !fields["paused"] || !validStationJobs(status.Jobs) {
			return false
		}
		seen[status.Slot] = true
		if fields["pairId"] {
			if revision < 32 || !s.validOfferID(status.PairID) || s.hasOfferID(status.PairID) {
				return false
			}
			s.registeredIDs[status.Slot] = status.PairID
		}
		row.Online, row.Paused, row.Jobs = status.Online, status.Paused, status.Jobs
		if !s.loadSettings(row, status.Local) {
			return false
		}
		s.rows[row.Slot] = row
	}
	return true
}

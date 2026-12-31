package workspace

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// Keep the synthetic counter exact for JSON consumers. The study sidecar
// contains no endpoint, authentication data, authorization or client file.
const maxOfferSerial = 1<<53 - 1

type nativePendingSlot struct {
	Slot        int    `json:"slot"`
	PairID      string `json:"pairId"`
	Expires     string `json:"expires"`
	StationDays int    `json:"stationDays"`
}

func (s *stationSet) nativePending() map[string]any {
	rows := []nativePendingSlot{}
	for n, p := range s.pending {
		if p.id != "" {
			rows = append(rows, nativePendingSlot{n, p.id, p.expires.Format(time.RFC3339), p.stationDays})
		}
	}
	// Keep the serial after revoking the last record. A restore must not
	// reissue the just-revoked ID even when no synthetic time has elapsed.
	return map[string]any{"serial": s.offerSerial, "slots": rows}
}

// Decode only the study sidecar. Expiry is evaluated by the host importer
// at the recorded clock, never taken from an input "waiting" flag.
func (s *stationSet) loadPending(raw []byte) bool {
	var rows []json.RawMessage
	keys, err := requestFields(raw, map[string]any{"serial": &s.offerSerial, "slots": &rows})
	if err != nil || len(keys) != 2 || s.offerSerial == 0 || s.offerSerial > maxOfferSerial || len(rows) > 3 {
		return false
	}
	for _, record := range rows {
		var v nativePendingSlot
		fields, e := requestFields(record, map[string]any{"slot": &v.Slot, "pairId": &v.PairID, "expires": &v.Expires, "stationDays": &v.StationDays})
		if e != nil || len(fields) != 4 || v.Slot < 1 || v.Slot > 3 || s.pending[v.Slot].id != "" || v.StationDays < 0 || v.StationDays > 3650 || s.hasOfferID(v.PairID) {
			return false
		}
		expires, ok := telemetryTime(v.Expires)
		if !s.validOfferID(v.PairID) || !ok || expires.IsZero() {
			return false
		}
		s.pending[v.Slot] = stationOffer{id: v.PairID, expires: expires, stationDays: v.StationDays}
	}
	return true
}

func (s *stationSet) validOfferID(raw string) bool {
	id, err := strconv.ParseUint(raw, 16, 64)
	return err == nil && id > 0 && id <= s.offerSerial && fmt.Sprintf("%016x", id) == raw
}

func (s *stationSet) hasOfferID(id string) bool {
	if id == "" {
		return false
	}
	for n, p := range s.pending {
		if p.id == id || s.registeredIDs[n] == id {
			return true
		}
	}
	return false
}

func (s *stationSet) conflictingOffers(other *stationSet) bool {
	if s.offerSerial == other.offerSerial {
		return true
	}
	for n, p := range s.pending {
		if other.hasOfferID(p.id) || other.hasOfferID(s.registeredIDs[n]) {
			return true
		}
	}
	return false
}

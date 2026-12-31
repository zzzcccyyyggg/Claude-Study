package main

import "reflect"

// This observation is scoped to the generation registered in one slot.
// An obsolete desktop cannot put its replacement online, and reporting a
// connection never adds, removes, grants or implicitly selects a station.
func (z *zoneSession) stationLink(q zoneInput) (row, error) {
	if z.legacyV31 || q.PairID == "" || (q.Mode != "online" && q.Mode != "offline") ||
		!reflect.DeepEqual(q, zoneInput{Op: "station-link", ID: q.ID, Slot: q.Slot, Mode: q.Mode, PairID: q.PairID}) {
		return nil, errNoTurn
	}
	online := q.Mode == "online"
	setLink := z.manager.SetStationLink
	if z.legacyV33 {
		setLink = z.manager.SetStationLinkV33
	}
	changed, err := setLink(q.ID, q.Slot, q.PairID, online)
	if err != nil {
		return nil, errNoTurn
	}
	if changed {
		z.discardLiveObservation(q.ID, q.Slot)
	}
	return row{"action": q.Op, "id": q.ID, "slot": q.Slot, "online": online}, nil
}

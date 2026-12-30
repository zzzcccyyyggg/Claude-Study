package main

import (
	"encoding/json"
	"slices"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

// An observation batch replaces the live readings. Retain only the two
// durable fields of another paired station, never its workload, availability,
// pending offer, version or grants. An explicit empty fixture clears all.
func (z *zoneSession) retainStationSeen(id string, q *workspace.TelemetryFixture) {
	if len(z.telemetry[id].Slots) == 0 {
		return
	}
	_, rows, err := z.manager.StationInventory(id)
	if err != nil {
		return
	}
	for _, slot := range rows {
		if slices.ContainsFunc(q.Slots, func(v workspace.TelemetryObservation) bool { return v.Slot == slot.Slot }) {
			continue
		}
		if raw := z.stationSeen(id, slot.Slot); raw != nil {
			q.Slots = append(q.Slots, workspace.TelemetryObservation{Slot: slot.Slot, Seen: raw})
		}
	}
}

func cleanStationSeen(raw []byte) []byte {
	v := workspace.ReadTelemetrySeen(raw)
	if v.LastOnline == "" && v.LastXfer == nil {
		return nil
	}
	data, _ := json.Marshal(v)
	return data
}

func (z *zoneSession) stationSeen(id string, slot int) []byte {
	for _, v := range z.telemetry[id].Slots {
		if v.Slot == slot {
			return cleanStationSeen(v.Seen)
		}
	}
	return nil
}

func stationSeenPath(id string, slot int) string {
	leaf := [...]string{"", "seen.json", "seen-2.json", "seen-3.json"}
	return "var/lib/workspace-compute/" + id + "/" + leaf[slot]
}

// Full backups already replay telemetry from their transcript. Keep their
// projection stable, including old backups predating these optional files.
func (z *zoneSession) exportStationSeen(id string, tree wxbridge.BridgeTree) error {
	if len(z.telemetry[id].Slots) == 0 {
		return nil
	}
	_, rows, err := z.manager.StationInventory(id)
	if err != nil {
		return errHostTree
	}
	for _, slot := range rows {
		if data := z.stationSeen(id, slot.Slot); data != nil {
			tree[stationSeenPath(id, slot.Slot)] = append(data, '\n')
		}
	}
	return nil
}

// Inventory is already loaded. Unknown stations and non-workspace records
// stay in rest and cause the outer import to fail. Never install a new slot.
func (z *zoneSession) importStationSeen(id string, rest wxbridge.BridgeTree) error {
	_, rows, err := z.manager.StationInventory(id)
	if err != nil {
		return errHostTree
	}
	q := workspace.TelemetryFixture{}
	for _, slot := range rows {
		key := stationSeenPath(id, slot.Slot)
		data, found := rest[key]
		if !found {
			continue
		}
		delete(rest, key)
		if raw := cleanStationSeen(data); raw != nil {
			q.Slots = append(q.Slots, workspace.TelemetryObservation{Slot: slot.Slot, Seen: raw})
		}
	}
	if len(q.Slots) > 0 {
		if z.telemetry == nil {
			z.telemetry = map[string]workspace.TelemetryFixture{}
		}
		z.telemetry[id] = q
	}
	return nil
}

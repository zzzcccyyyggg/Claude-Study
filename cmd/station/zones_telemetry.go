package main

import (
	"encoding/json"
	"slices"
	"wscompute/proto"
	"wscompute/workspace"
)

// Observations are specific to an allocation. They are not a registration,
// cannot grant a tier, and never serve as the source for station selection.
func (z *zoneSession) dropTelemetry(id string, slot int) {
	q, ok := z.telemetry[id]
	if !ok {
		return
	}
	if slot != 0 {
		q.Slots = slices.DeleteFunc(q.Slots, func(v workspace.TelemetryObservation) bool { return v.Slot == slot })
		if len(q.Slots) > 0 {
			z.telemetry[id] = q
			return
		}
	}
	delete(z.telemetry, id)
}

func (z *zoneSession) saveObservation(id string, q workspace.TelemetryFixture) {
	if z.telemetry == nil {
		z.telemetry = map[string]workspace.TelemetryFixture{}
	}
	// Carry forward the last valid read for a temporarily missing station.
	for i := range q.Slots {
		v := &q.Slots[i]
		if len(v.Seen) == 0 {
			for _, old := range z.telemetry[id].Slots {
				if old.Slot == v.Slot {
					v.Seen = old.Seen
					break
				}
			}
		}
		if seen, updated := workspace.NextTelemetrySeen(z.now, v.Body, v.Seen); updated {
			v.Seen, _ = json.Marshal(seen)
		}
	}
	z.telemetry[id] = q
}

func (z *zoneSession) captureStation(id string, slot int, st *proto.PcStatus) {
	b, _ := json.Marshal(st)
	q := z.telemetry[id]
	q.Slots = slices.Clone(q.Slots)
	for i, v := range q.Slots {
		if v.Slot == slot {
			q.Slots[i].Body = b
			q.Slots[i].Unavailable = false
			z.saveObservation(id, q)
			return
		}
	}
	q.Slots = append(q.Slots, workspace.TelemetryObservation{Slot: slot, Body: b})
	z.saveObservation(id, q)
}

func (z *zoneSession) stationReport(id string, raw []byte) (workspace.ComputeStatus, error) {
	if len(raw) != 0 {
		q, e := workspace.ParseTelemetryFixture(raw)
		if e != nil {
			return workspace.ComputeStatus{}, e
		}
		if _, e = z.manager.ComputeTelemetry(id, z.now, q); e != nil {
			return workspace.ComputeStatus{}, e
		}
		if len(q.Slots) == 0 && q.MaxStations == 0 && q.WindowsVersion == "" && q.MacVersion == "" {
			z.dropTelemetry(id, 0)
		} else {
			z.saveObservation(id, q)
		}
	}
	if q, ok := z.telemetry[id]; ok {
		return z.manager.ComputeTelemetry(id, z.now, q)
	}
	return z.manager.ComputeStatus(id)
}

func panelTelemetry(out row, v workspace.TelemetryFields, online, waiting, main bool) {
	if v.Version != "" {
		out["version"] = v.Version
	}
	if v.LastOnline != "" {
		out["lastOnline"] = v.LastOnline
	}
	if v.Pending != nil && !v.Pending.Expired {
		out["pendingExpires"] = v.Pending.Expires
		out["waiting"] = waiting
	}
	if !main {
		return
	}
	const maxSafe = 1<<53 - 1
	if x := v.LastXfer; x != nil && x.Bytes <= maxSafe && x.Ms <= maxSafe {
		out["lastXfer"] = *x
	}
	if !online {
		return
	}
	if v.UpdateVersion != "" {
		out["updateVersion"] = v.UpdateVersion
	}
	if v.RTTms != nil {
		out["rttMs"] = *v.RTTms
	}
	if v.Since != "" {
		out["since"] = v.Since
	}
	if v.VMDesktopConnected != nil {
		out["vmDesktopConnected"] = *v.VMDesktopConnected
	}
	if v.VMWebSharing != nil {
		out["vmWebSharing"] = *v.VMWebSharing
	}
	if w := v.Workload; w != nil {
		out["workload"] = row{"maxJobs": w.MaxJobs, "cpuPercent": w.CPUPercent, "memoryMB": w.MemoryMB, "running": w.Running}
	}
}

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

// Supersede a detached pending observation without erasing its station's
// last-seen data or a neighboring slot's measurements.
func (z *zoneSession) clearObservedOffer(id string, slot int) bool {
	q := z.telemetry[id]
	removed := false
	for i, v := range q.Slots {
		if v.Pending != nil && (slot == 0 || slot == v.Slot) {
			q.Slots[i].Pending = nil
			removed = true
		}
	}
	return removed
}

func (z *zoneSession) saveObservation(id string, q workspace.TelemetryFixture, changedSlot int) {
	if z.telemetry == nil {
		z.telemetry = map[string]workspace.TelemetryFixture{}
	}
	// Carry forward the last valid read for a temporarily missing station.
	for i := range q.Slots {
		v := &q.Slots[i]
		// A task on one station is not evidence of a new reading on another.
		if !z.legacyStationPolicy && changedSlot != 0 && changedSlot != v.Slot {
			continue
		}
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
	if !z.legacyV19 && changedSlot == 0 {
		z.retainStationSeen(id, &q)
	}
	z.telemetry[id] = q
}

func (z *zoneSession) captureStation(id string, slot int, st *proto.PcStatus) {
	b, _ := json.Marshal(st)
	q := z.telemetry[id]
	q.Slots = slices.Clone(q.Slots)
	i := slices.IndexFunc(q.Slots, func(v workspace.TelemetryObservation) bool { return v.Slot == slot })
	if i < 0 {
		i = len(q.Slots)
		q.Slots = append(q.Slots, workspace.TelemetryObservation{Slot: slot})
	}
	q.Slots[i].Body = b
	q.Slots[i].Unavailable = false
	z.saveObservation(id, q, slot)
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
			z.saveObservation(id, q, 0)
		}
	}
	return z.stationView(id)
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

// A station can leave and return without changing its allocation. Keep
// only the validated history and pending offer, never the live counters.
func (z *zoneSession) discardLiveObservation(id string, slot int) {
	for _, r := range z.routes {
		if r.work == id && r.slots[slot] != nil {
			r.slots[slot].resetPortStream()
		}
	}
	q, ok := z.telemetry[id]
	if !ok {
		return
	}
	for i, v := range q.Slots {
		if v.Slot != slot {
			continue
		}
		q.Slots[i].Body = nil
		q.Slots[i].Unavailable = false
		return
	}
}

// Older histories cannot distinguish a pre-expiry observation from a
// later response. Only after validating the old prefix drop expired samples.
func (z *zoneSession) discardExpiredObservations() {
	for id := range z.telemetry {
		_, rows, e := z.manager.StationInventory(id)
		if e != nil {
			continue
		}
		for _, r := range rows {
			if r.Expired {
				z.discardLiveObservation(id, r.Slot)
			}
		}
	}
}

func (z *zoneSession) expireStations() {
	changes := z.manager.ExpireStationSlots(z.now)
	if z.vmEnabled {
		for _, r := range z.routes {
			for _, s := range r.slots {
				s.expireVMPorts(z.now)
			}
		}
	}
	if z.legacyStationPolicy {
		return
	}
	for id, slots := range changes {
		for _, slot := range slots {
			z.discardLiveObservation(id, slot)
		}
	}
}

// A new observation can report a live gateway after the deadline. A
// cached pre-expiry success cannot. Neither case authorizes another job.
func (z *zoneSession) stationView(id string) (workspace.ComputeStatus, error) {
	q, has := z.telemetry[id]
	if z.legacyStationPolicy {
		if has {
			return z.manager.ComputeTelemetry(id, z.now, q)
		}
		return z.manager.ComputeStatus(id)
	}
	base, err := z.manager.ComputeStatus(id)
	if err != nil {
		return base, err
	}
	for _, r := range base.Stations {
		if !r.Expired {
			continue
		}
		idx := slices.IndexFunc(q.Slots, func(v workspace.TelemetryObservation) bool { return v.Slot == r.Slot })
		if idx >= 0 && len(q.Slots[idx].Body) != 0 {
			continue
		}
		// Do not change the stored fixture during a query or admin preview.
		q.Slots = slices.Clone(q.Slots)
		if idx < 0 {
			q.Slots = append(q.Slots, workspace.TelemetryObservation{Slot: r.Slot, Unavailable: true})
		} else {
			q.Slots[idx].Unavailable = true
		}
		has = true
	}
	if !has {
		z.applyDesktopReport(&base)
		return base, nil
	}
	if z.legacySlotList {
		view, err := z.manager.ComputeTelemetry(id, z.now, q)
		if err == nil {
			z.applyDesktopReport(&view)
		}
		return view, err
	}
	report, err := z.manager.ComputeTelemetryAllSlots(id, z.now, q)
	if err == nil {
		// A pending offer on a higher slot is visible even when the host
		// limit was lowered. Preserve the pre-filtered list for old events.
		for _, s := range report.Stations {
			if s.Slot > base.MaxStations && !s.Paired {
				z.usedSlotList = true
				break
			}
		}
	}
	if err == nil {
		z.applyDesktopReport(&report)
	}
	return report, err
}

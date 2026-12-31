package main

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"time"

	"wscompute/workspace"
)

// The scheduler uses the panel clock, not the bridge's simulated clock.
// Save only the latest reading for each station between two user actions.
// A quiet panel must not eventually fill all 512 business event slots.
type panelReading struct {
	After int
	ID    string
	Slot  int
	Seen  workspace.TelemetrySeen
}

func panelReadingCost(all []panelReading) int {
	if len(all) == 0 {
		return 0
	}
	return len(nativeJSON(all)) + 16
}

func keepPanelReading(all []panelReading, reading panelReading) []panelReading {
	for i := len(all) - 1; i >= 0 && all[i].After == reading.After; i-- {
		if all[i].Slot == reading.Slot && all[i].ID == reading.ID {
			all[i] = reading
			return all
		}
	}
	return append(all, reading)
}

// Applying a saved reading never contacts a worker, sets a permission or
// advances a clock. Refuse a reading for an absent or inactive pairing.
func (z *zoneSession) applyPanelReading(r panelReading) bool {
	if r.Slot < 1 || r.Slot > 3 || r.Seen.LastOnline == "" {
		return false
	}
	body := nativeJSON(r.Seen)
	if !reflect.DeepEqual(r.Seen, workspace.ReadTelemetrySeen(body)) {
		return false
	}
	status, e := z.manager.ComputeStatus(r.ID)
	if e != nil || !status.Enabled || !slices.ContainsFunc(status.Stations, func(s workspace.ComputeSlot) bool {
		return s.Slot == r.Slot && s.Paired && s.Online && !s.Expired
	}) {
		return false
	}
	q := z.telemetry[r.ID]
	q.Slots = slices.Clone(q.Slots)
	i := slices.IndexFunc(q.Slots, func(v workspace.TelemetryObservation) bool { return v.Slot == r.Slot })
	if i < 0 {
		i = len(q.Slots)
		q.Slots = append(q.Slots, workspace.TelemetryObservation{Slot: r.Slot})
	}
	v := &q.Slots[i]
	v.Seen = body
	if x := r.Seen.LastXfer; x != nil {
		var live map[string]json.RawMessage
		if json.Unmarshal(v.Body, &live) == nil && string(live["online"]) == "true" {
			live["last_xfer"] = nativeJSON(x)
			v.Body = nativeJSON(live)
		}
	}
	if z.telemetry == nil {
		z.telemetry = make(map[string]workspace.TelemetryFixture)
	}
	z.telemetry[r.ID] = q
	return true
}

// Caller holds p.mu. Reading existing station workers is best effort.
// Build the complete next projection off to the side. A failed write must
// not advertise an uncommitted heartbeat or prevent other panel operations.
func (p *localPanel) pollStationAt(ctx context.Context, at time.Time) {
	z := p.z
	if ctx.Err() != nil || p.storeFailed || z == nil || z.fenced || z.replaying || !hostTime(at) {
		return
	}
	// Unlike an online timestamp, a successful retry can withdraw a chat
	// route or replace an installed policy. Commit it as an ordinary host
	// action, even when no station worker is connected. Keep the live
	// readings on the panel clock below, outside this event.
	if z.hostContactsPending() || z.manager.HostRefreshPending() {
		q := zoneInput{Op: "admin", Admin: &adminInput{
			Argv: []string{"fw-compat"}, Payload: json.RawMessage(`{"computeSeen":[]}`),
		}}
		result, err := z.persistEvent(ctx, q)
		if z.fenced {
			p.storeFailed = true
			return
		}
		if err != nil || result["ok"] != true || ctx.Err() != nil {
			return
		}
	}
	p.recordPanelPoll(ctx, at, z.pollGateways(""))
}

func (p *localPanel) recordPanelPoll(ctx context.Context, at time.Time, batch []stationPoll) {
	if len(batch) == 0 {
		return
	}
	z := p.z
	projected := zoneSession{manager: z.manager, telemetry: maps.Clone(z.telemetry)}
	var after int
	var samples []panelReading
	if z.history != nil {
		if z.history.full || len(z.history.Events) == 0 {
			return
		}
		after = len(z.history.Events)
		if z.history.Events[after-1].Revision < 23 {
			return // Do not attach new observations to the old transcript.
		}
		samples = slices.Clone(z.history.StationPolls)
	}
	changed := false
	for _, r := range batch {
		if r.Body == nil || !r.Body.Online || r.WriteFailed {
			continue
		}
		next, ok := workspace.NextTelemetrySeen(at, nativeJSON(r.Body), projected.stationSeen(r.ID, r.Slot))
		if !ok {
			continue
		}
		sample := panelReading{After: after, ID: r.ID, Slot: r.Slot, Seen: next}
		if projected.applyPanelReading(sample) {
			changed = true
			samples = keepPanelReading(samples, sample)
		}
	}
	if !changed || ctx.Err() != nil {
		return
	}
	if h := z.history; h != nil {
		previous := h.StationPolls
		delta := panelReadingCost(samples) - panelReadingCost(previous)
		if delta > historyLimit-256-h.used {
			return
		}
		h.StationPolls = samples
		h.used += delta
		// Reserve the existing replies, downloads and crash recovery first.
		_, ok := z.eventBudget(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"fw-compat"}}})
		if !ok || z.store != nil && z.save(z.store, "") != nil {
			h.StationPolls = previous
			h.used -= delta
			return
		}
	}
	z.telemetry = projected.telemetry
}

// Restore each observation immediately after its preceding event, before
// replaying any change to a station slot, allocation or worker inventory.
func (z *zoneSession) restorePanelReadings(all *[]panelReading, after int) bool {
	var handled [8][3]bool
	for len(*all) > 0 && (*all)[0].After == after {
		r := (*all)[0]
		if len(r.ID) != 4 || r.ID[:3] != "ws0" || r.ID[3] < '1' || r.ID[3] > '8' || r.Slot < 1 || r.Slot > 3 {
			return false
		}
		present := &handled[r.ID[3]-'1'][r.Slot-1]
		if *present || !z.applyPanelReading(r) {
			return false
		}
		*present = true
		*all = (*all)[1:]
	}
	return len(*all) == 0 || (*all)[0].After > after
}

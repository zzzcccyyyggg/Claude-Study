package main

import (
	"slices"
	"time"
	"wscompute/orca"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Each allocation gets an independent queue, OCR baseline, station scratch
// space and outbound offers. The manager and simulated clock belong to the host.
func newZoneHost(m *workspace.Manager) *zoneSession {
	return &zoneSession{zoneRoute: &zoneRoute{}, now: time.Now().UTC().Truncate(time.Second), manager: m, routes: map[string]*zoneRoute{}, names: map[string]string{}}
}
func (z *zoneSession) routeFor(id string) (*zoneRoute, error) {
	c, ok := z.manager.Get(id)
	if !ok {
		return nil, workspace.ErrNotFound
	}
	if c.Role != workspace.Comm || c.State == "destroyed" || !z.manager.ValidTarget(id) {
		return nil, workspace.ErrDenied
	}
	return z.routeWithControl(id, c)
}

// The caller verifies the original target allocation. A cold import can
// also restore an inactive communication area with no enabled chats.
func (z *zoneSession) routeWithControl(id string, c workspace.Record) (*zoneRoute, error) {
	if existing := z.routes[id]; existing != nil {
		return existing, nil
	}
	if z.serial >= 1<<24 {
		return nil, workspace.ErrCapacity
	}
	raw, err := z.hostControlJSON(id)
	if err != nil {
		return nil, err
	}
	w, err := z.controlReader().New(raw)
	if err != nil {
		return nil, err
	}
	if _, pending := z.hostContacts[id]; pending {
		f := z.manager.HostProfile()
		w.HoldChannels(!f.Private, !f.Group)
	}
	mode, _, _ := z.manager.StationInventory(c.Target)
	r := &zoneRoute{
		literalNames: z.legacyV34,
		allocation:   z.serial,
		comm:         id, work: c.Target, wechat: w, roster: string(raw), slots: map[int]*localSlot{}, turns: map[string]*zoneTurn{}, stationMode: mode,
		outbound: wxbridge.NewOutbound(true), queue: orca.NewForAllocation(func() time.Time { return z.now }, z.serial),
	}
	if z.legacyClock {
		r.activity = orca.LegacyActivityLedger()
	}
	z.serial++
	if req, ok := z.unboundModes[id]; ok {
		r.controlMode, r.controlSeq = req.mode, req.seq
		delete(z.unboundModes, id)
	}
	z.routes[id] = r
	return r, nil
}
func (z *zoneSession) activate(id string) error {
	r, e := z.routeFor(id)
	if e != nil {
		return e
	}
	z.zoneRoute = r
	r.wechat.SetReady(z.ingressReady())
	return nil
}
func (r *zoneRoute) close() {
	r.closeSlots()
	r.closeAssistant()
	r.archive.close()
	for _, t := range r.turns {
		t.closeTransfer()
	}
	if r.outputs != nil {
		_ = r.outputs.server.Close()
		r.outputs = nil
	}
	if r.inbox != nil {
		_ = r.inbox.Close()
		r.inbox = nil
		r.inboxTimes = nil
	}
	if r.xferWorker != nil {
		_ = r.xferWorker.Close()
		r.xferWorker = nil
	}
}

func (r *zoneRoute) closeSlots() {
	for n, s := range r.slots {
		s.close()
		delete(r.slots, n)
	}
}
func (z *zoneSession) close() {
	if z.homes != nil {
		z.homes.tree.Close()
		z.homes = nil
	}
	for _, r := range z.routes {
		r.close()
	}
}
func (z *zoneSession) retire(id string, keep bool) (any, error) {
	return z.retireObserved(id, keep, nil)
}

func (z *zoneSession) retireObserved(id string, keep bool, raw []byte) (any, error) {
	defer z.prunePairs()
	previous, existed := z.manager.Get(id)
	view := row{"id": id, "state": "destroyed", "homeKept": keep}
	if z.legacyEvents {
		if err := z.manager.Destroy(id, keep); err != nil {
			return nil, err
		}
	} else {
		result, e := z.manager.DestroyObserved(id, keep, raw)
		if e != nil {
			if result.ChannelsRetired {
				z.forgetNewComm(id)
				z.stationDisconnected(id, 0)
				for _, r := range z.routes {
					if r.comm == id || r.work == id {
						r.closeSlots()
					}
				}
				z.dropTelemetry(id, 0)
			}
			if result.Changed {
				z.refreshBindings()
			}
			return result, e
		}
		if result.Leftovers != nil {
			view["leftovers"] = result.Leftovers
		}
		if result.Deleted {
			view["deleted"] = true
		}
	}
	z.forgetNewComm(id)
	if keep && existed && previous.Role == workspace.Comm {
		if r := z.routes[id]; r != nil {
			if z.keptModes == nil {
				z.keptModes = make(map[string]keptMode)
			}
			z.keptModes[id] = keptMode{previous.User, r.wechat.SavedMode(), r.loop.monitor.read(z.now)}
		}
	} else {
		delete(z.keptModes, id)
	}
	z.dropTelemetry(id, 0)
	z.orcaRuntime.Forget(id)
	z.cleanup.ForgetAllocation(id)
	delete(z.unboundModes, id)
	delete(z.hostContacts, id)
	z.egress.Forget(id)
	_ = z.catalog.SetReference(id, "", nil, z.now.Unix())
	for key, r := range z.routes {
		if r.comm == id || r.work == id {
			r.close()
			delete(z.routes, key)
			if z.zoneRoute == r {
				z.zoneRoute = &zoneRoute{}
			}
		}
	}
	if !keep {
		delete(z.names, id)
	}
	return view, nil
}

func (z *zoneSession) hostAction(q zoneInput) (row, error) {
	if q.Message != nil || q.Roster != nil || q.Answer != "" || q.Task != "" || q.Zone != "" || q.Seconds != 0 || q.Sequence != 0 || q.Slot != 0 || len(q.Params) > 0 {
		return nil, errNoTurn
	}
	if q.Op == "use-comm" {
		if q.Mode != "" {
			return nil, errNoTurn
		}
		if e := z.activate(q.ID); e != nil {
			return nil, e
		}
		return row{"action": "using", "comm": z.comm, "work": z.work}, nil
	}
	if q.Stations == nil {
		return nil, errNoTurn
	}
	mode, old, e := z.manager.StationInventory(q.ID)
	if e != nil {
		return nil, e
	}
	if q.Mode != "" {
		mode = q.Mode
	}
	set := z.manager.SetStationsAt
	if z.legacyV33 {
		set = z.manager.SetStationsAtV33
	}
	if e = set(q.ID, mode, *q.Stations, z.now); e != nil {
		return nil, e
	}
	// A new pairing consumes the offer and starts with no history from
	// the prior occupant. A reachability or mode change keeps the pairing.
	// Only reset the affected slots, not the workspace-wide observations.
	if report, ok := z.telemetry[q.ID]; ok && !z.legacyV21 {
		var added [4]bool
		for _, next := range *q.Stations {
			added[next.Slot] = true
		}
		for _, prev := range old {
			added[prev.Slot] = false
		}
		report.Slots = slices.DeleteFunc(report.Slots, func(v workspace.TelemetryObservation) bool {
			return added[v.Slot]
		})
		z.telemetry[q.ID] = report
	}
	for _, prev := range old {
		retained, exists := false, false
		for _, v := range *q.Stations {
			if prev.Slot == v.Slot {
				exists = true
			}
			if prev.Slot == v.Slot && prev.Online == v.Online && prev.Paused == v.Paused {
				retained = true
			}
		}
		if !exists {
			z.stationDisconnected(q.ID, prev.Slot)
		}
		if !retained {
			if exists && !z.legacyStationPolicy {
				z.discardLiveObservation(q.ID, prev.Slot)
			} else {
				z.dropTelemetry(q.ID, prev.Slot)
			}
		}
	}
	for _, r := range z.routes {
		if r.work != q.ID {
			continue
		}
		r.stationMode = mode
		for _, prev := range old {
			found := false
			for _, next := range *q.Stations {
				if next.Slot == prev.Slot {
					found = true
				}
			}
			if !found && r.slots[prev.Slot] != nil {
				r.slots[prev.Slot].close()
				delete(r.slots, prev.Slot)
			}
		}
	}
	_, list, _ := z.manager.StationInventory(q.ID)
	return row{"action": "stations", "id": q.ID, "mode": mode, "stations": list}, nil
}

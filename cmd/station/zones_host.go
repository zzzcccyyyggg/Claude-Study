package main

import (
	"time"
	"wscompute/orca"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Each allocation gets an independent queue, OCR baseline, station scratch
// space and outbound offers. The manager and simulated clock belong to the host.
func newZoneHost(m *workspace.Manager) *zoneSession {
	return &zoneSession{zoneRoute: &zoneRoute{}, now: time.Now().UTC(), manager: m, routes: map[string]*zoneRoute{}, names: map[string]string{}}
}
func (z *zoneSession) routeFor(id string) (*zoneRoute, error) {
	c, ok := z.manager.Get(id)
	if !ok {
		return nil, workspace.ErrNotFound
	}
	if c.Role != workspace.Comm || c.State == "destroyed" || !z.manager.ValidTarget(id) {
		return nil, workspace.ErrDenied
	}
	if existing := z.routes[id]; existing != nil {
		return existing, nil
	}
	if z.serial >= 1<<24 {
		return nil, workspace.ErrCapacity
	}
	raw, err := z.manager.ControlJSON(id)
	if err != nil {
		return nil, err
	}
	w, err := wxbridge.NewFromControl(raw)
	if err != nil {
		return nil, err
	}
	mode, _, _ := z.manager.StationInventory(c.Target)
	r := &zoneRoute{
		allocation: z.serial,
		comm:       id, work: c.Target, wechat: w, roster: string(raw), slots: map[int]*localSlot{}, turns: map[string]*zoneTurn{}, stationMode: mode,
		outbound: wxbridge.NewOutbound(true), queue: orca.NewForAllocation(func() time.Time { return z.now }, z.serial),
	}
	z.serial++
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
	for n, s := range r.slots {
		s.close()
		delete(r.slots, n)
	}
}
func (z *zoneSession) close() {
	for _, r := range z.routes {
		r.close()
	}
}
func (z *zoneSession) retire(id string, keep bool) (any, error) {
	if err := z.manager.Destroy(id, keep); err != nil {
		return nil, err
	}
	z.orcaRuntime.Forget(id)
	z.cleanup.ForgetAllocation(id)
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
	return row{"id": id, "state": "destroyed", "homeKept": keep}, nil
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
	if e = z.manager.SetStations(q.ID, mode, *q.Stations); e != nil {
		return nil, e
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

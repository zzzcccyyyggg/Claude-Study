package main

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"wscompute/workspace"
)

// Only the HTTP listing is allowed to show a previous observation. Keep
// neither station permissions nor a whole detail response in this cache.
type panelComputeEntry struct {
	badge   row
	next    time.Time
	running bool
}

type panelComputeCache struct {
	entries map[string]*panelComputeEntry
	workers sync.WaitGroup
	stopped bool
	clock   func() time.Time
	enqueue func(func()) // deterministic task queue in tests
}

func (c *panelComputeCache) now() time.Time {
	if c.clock != nil {
		return c.clock()
	}
	return time.Now()
}

func (c *panelComputeCache) entry(id string) *panelComputeEntry {
	if c.entries == nil {
		c.entries = make(map[string]*panelComputeEntry)
	}
	if c.entries[id] == nil {
		c.entries[id] = &panelComputeEntry{}
	}
	return c.entries[id]
}

func (e *panelComputeEntry) remember(now time.Time, v workspace.ComputeStatus, ok bool) {
	e.badge = nil
	e.next = now.Add(15 * time.Second)
	if ok {
		e.badge = computeBadge(v)
		if !v.Enabled {
			e.next = now.Add(10 * time.Minute)
		}
	}
}

// The initiating request always gets the old badge, even at the TTL
// boundary. Only a later request sees the completed refresh. Like the
// foreground handlers, the background observation runs under p.mu.
func (p *localPanel) refreshCompute(id string) row {
	c := &p.computeCache
	e := c.entry(id)
	if !e.running && !c.now().Before(e.next) {
		e.running = true
		read := func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			// A destroyed and reallocated workspace may have the same ID.
			if c.stopped || c.entries[id] != e {
				return
			}
			// Read only local observations. In particular, never poll a
			// worker, change the event's slot-list mode, or write history.
			z := p.z
			view := zoneSession{manager: z.manager, now: z.now, telemetry: z.telemetry}
			v, err := view.stationView(id)
			e.remember(c.now(), v, err == nil)
			e.running = false
		}
		if c.enqueue != nil {
			c.enqueue(read)
		} else {
			c.workers.Add(1)
			go func() {
				defer c.workers.Done()
				read()
			}()
		}
	}
	return maps.Clone(e.badge)
}

// Called without p.mu after HTTP shutdown and before the host is closed.
func (p *localPanel) stopComputeCache() {
	p.mu.Lock()
	p.computeCache.stopped = true
	p.computeCache.entries = nil
	p.bridgeCache = nil
	p.mu.Unlock()
	p.computeCache.workers.Wait()
}

// The status command already ran for a detail or a successful action.
// Reuse its sanitized response instead of performing a third observation.
func panelBadgeSource(data row) workspace.ComputeStatus {
	slot := func(v row) workspace.ComputeSlot {
		s := workspace.ComputeSlot{Paired: v["paired"] == true, Waiting: v["waiting"] == true,
			Online: v["online"] == true, Paused: v["paused"] == true}
		s.LastOnline, _ = v["lastOnline"].(string)
		return s
	}
	first := slot(data)
	v := workspace.ComputeStatus{Enabled: data["enabled"] == true, Paired: first.Paired,
		Waiting: first.Waiting, Online: first.Online, Paused: first.Paused, TelemetryFields: first.TelemetryFields}
	list, _ := data["stations"].([]row)
	for _, r := range list {
		v.Stations = append(v.Stations, slot(r))
	}
	return v
}

// The HTTP clock advances independently of the synthetic history clock.
// An online registration alone is not evidence of a status observation.
// The detail response exposes a transfer only for slot one, although a
// valid transfer-only seen record may exist for another paired slot.
func (p *localPanel) projectLastOnline(id string, data row, now time.Time) {
	stamp := now.UTC().Format(time.RFC3339)
	observed := func(r row) bool {
		last, _ := r["lastOnline"].(string)
		return last != "" || r["lastXfer"] != nil
	}
	first := observed(data)
	list, _ := data["stations"].([]row)
	for _, r := range list {
		if r["online"] != true || r["paired"] != true {
			continue
		}
		slot, _ := r["slot"].(int)
		has := observed(r) || slot == 1 && first
		if !has {
			for _, v := range p.z.telemetry[id].Slots {
				if v.Slot == slot && workspace.ReadTelemetrySeen(v.Seen).LastXfer != nil {
					has = true
					break
				}
			}
		}
		if has {
			r["lastOnline"] = stamp
			if slot == 1 {
				first = true
			}
		}
	}
	if first && data["paired"] == true && data["online"] == true {
		data["lastOnline"] = stamp
	}
}

// Split the editable inventory out of the synchronous CLI projection.
// A missing telemetry sample must never present a paired station as an
// empty checkbox. The manager still has the inventory if the sample failed.
func (p *localPanel) projectComputeItem(item row) {
	id, _ := item["id"].(string)
	info, _ := item["compute"].(row)
	delete(item, "compute")
	if id == "" || item["role"] != workspace.Work || item["state"] == "destroyed" {
		delete(p.computeCache.entries, id)
		return
	}
	if item["state"] != "running" && item["state"] != "stopped" {
		return
	}
	if info != nil {
		inventory := row{}
		for _, k := range []string{"mode", "stations", "taskEnabled", "localTaskDisabled"} {
			if value, ok := info[k]; ok {
				inventory[k] = value
			}
		}
		item["stationInventory"] = inventory
	} else if item["computeDisabled"] != true {
		m := p.z.manager
		mode, list, err := m.StationInventory(id)
		policy, policyErr := m.ComputeStatus(id)
		if err == nil && policyErr == nil {
			var blocked []int
			for i := range list {
				list[i].Jobs = nil
				d, err := m.DesktopStation(id, list[i].Slot)
				if err == nil && d.Configured && !slices.Contains(d.Status.Mine, "task") {
					blocked = append(blocked, list[i].Slot)
				}
			}
			inventory := row{"mode": mode, "stations": list, "taskEnabled": len(policy.Set) > 0}
			if len(blocked) != 0 {
				inventory["localTaskDisabled"] = blocked
			}
			item["stationInventory"] = inventory
		}
	}
	if badge := p.refreshCompute(id); badge != nil {
		item["compute"] = badge
	}
}

// Called only while p.mu is held. Neither the stdin API nor replay goes
// through this projection. A failed action or detail leaves the cache alone.
func (p *localPanel) projectCompute(method, path string, result row) {
	c := &p.computeCache
	if c.stopped || result["ok"] != true {
		return
	}
	const collection = "/api/workspaces"
	data, _ := result["data"].(row)
	if path == collection {
		if method == "GET" {
			items, _ := result["data"].([]row)
			for _, item := range items {
				p.projectComputeItem(item)
			}
		} else if method == "POST" {
			id, _ := data["id"].(string)
			delete(c.entries, id)
		}
		return
	}
	rest, ok := strings.CutPrefix(path, collection+"/")
	if !ok {
		return
	}
	id, action, _ := strings.Cut(rest, "/")
	if method == "POST" && action == "destroy" {
		delete(c.entries, id)
		return
	}
	read := method == "GET" && action == "compute" && result["completed"] == 1
	update := method == "POST" && result["completed"] == 2 &&
		(action == "compute/tiers" || action == "compute/disconnect" || action == "compute/mode")
	// An applied operation with a failed follow-up read returns a 200
	// placeholder and only one completed step. Never cache that placeholder.
	if (read || update) && id != "" && data["id"] == id {
		now := c.now()
		if read {
			p.projectLastOnline(id, data, now)
		}
		c.entry(id).remember(now, panelBadgeSource(data), true)
	}
}

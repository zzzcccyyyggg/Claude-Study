package main

import (
	"encoding/json"
	"slices"
	"wscompute/workspace"
)

// computeBadge uses all paired slots. The top-level telemetry describes
// station one only and serves as a fallback for a report without rows.
func computeBadge(v workspace.ComputeStatus) row {
	if !v.Enabled {
		return nil
	}
	stations := v.Stations
	if len(stations) == 0 {
		stations = []workspace.ComputeSlot{{
			Paired: v.Paired, Waiting: v.Waiting, Online: v.Online, Paused: v.Paused,
			TelemetryFields: v.TelemetryFields,
		}}
	}
	paired, online, paused := 0, 0, 0
	waiting, last := false, ""
	for _, s := range stations {
		waiting = waiting || s.Waiting
		if !s.Paired {
			continue
		}
		paired++
		// Validated UTC timestamps sort chronologically.
		last = max(last, s.LastOnline)
		if s.Online {
			online++
			if s.Paused {
				paused++
			}
		}
	}
	badge := row{"paired": paired > 0, "waiting": paired == 0 && waiting,
		"online": online > 0, "paused": online > 0 && paused == online}
	if paired > 0 && online == 0 && last != "" {
		badge["lastOnline"] = last
	}
	if paired > 1 {
		badge["pairedCount"], badge["onlineCount"] = paired, online
	}
	return badge
}

func (z *zoneSession) bridgeObservation(c workspace.Record) []byte {
	r := z.routes[c.ID]
	if r == nil || c.State != "running" {
		return nil
	}
	// Direct ticks also publish status.json. Use its original timestamp,
	// including stale samples, without issuing a new observation on read.
	// Before the first direct tick keep the simulated component view. Old
	// mode changes included that view in their persisted pre-v15 replies.
	m := &r.loop.monitor
	if raw := m.read(z.now); m.watch != nil || raw != nil && !z.legacyMode {
		return raw
	}
	state := "running"
	switch {
	case r.yield.Blocked():
		state = "diag"
	case !c.Components["wxbridge"]:
		state = "off"
	case !c.Components["desktop"]:
		state = "no-window"
	case !z.manager.BridgeEnabled(c.ID):
		state = "not-ready"
	case r.wechat.Mode() == "manual":
		state = "paused"
	case !z.runtimeReady(c.ID, r.work) || z.manager.Authorize(c.ID, r.work) != nil:
		state = "not-ready"
	}
	raw, _ := json.Marshal(row{"state": state, "updatedAt": z.now.Unix(), "contacts": len(c.Contacts), "groups": len(c.Groups), "manual": r.wechat.Mode() == "manual"})
	return raw
}

func (z *zoneSession) panelItem(c workspace.Record, all []workspace.Record) row {
	view, _ := z.manager.SetupStatus(c.ID)
	item := row{"id": c.ID, "user": c.User, "role": c.Role, "state": c.State, "name": nil, "homeKept": c.HomeKept,
		"port": c.Port, "cpus": c.CPUs, "memoryMB": c.MemoryMB, "components": c.Components,
		"setupVersion": view.SetupVersion, "setupMissing": view.SetupMissing, "failedStep": view.FailedStep,
		"target": nil, "contact": nil, "contacts": nil, "groups": nil, "link": nil, "xfer": nil,
		"linkedFrom": []string{}, "xferFrom": []string{}, "openPorts": []int{}, "openPortNames": row{}}
	z.addLifecycle(item, c.ID)
	if status, e := z.egress.Status(c.ID, z.now.Unix(), z.manager, &z.catalog); e == nil && (status.Configured || status.Pending) {
		item["egress"] = status
	}
	if identity, e := z.manager.LocaleStatus(c.ID); e == nil && identity.Identity.Configured {
		item["identity"] = identity.Identity
	}
	if ports, e := z.manager.OpenPortStatus(c.ID); e == nil && len(ports.OpenPorts) > 0 {
		item["openPorts"], item["openPortNames"] = ports.OpenPorts, ports.OpenPortNames
	}
	if name, ok := z.names[c.ID]; ok {
		item["name"] = name
	}
	if c.Role == workspace.Comm {
		item["targetValid"] = z.manager.ValidTarget(c.ID)
		item["target"], item["contact"], item["contacts"] = c.Target, c.Contact, c.Contacts
		item["groups"] = append([]workspace.Group{}, c.Groups...)
		item["link"], item["xfer"] = c.Link, c.Xfer
		if !z.legacyMode {
			if state := z.modeStatus(c.ID); state["pending"] == true {
				item["modeRequest"] = state["requested"]
			}
		}
		if status := z.manager.PanelBridgeStatus(c.ID, z.bridgeObservation(c), z.now.Unix()); status != nil {
			item["wxbridge"] = status
		}
		return item
	}
	linked, files := []string{}, []string{}
	for _, other := range all {
		if other.Role != workspace.Comm || other.Target != c.ID || other.State == "destroyed" || !z.manager.ValidTarget(other.ID) {
			continue
		}
		if other.Link.Enabled {
			linked = append(linked, other.ID)
		}
		if other.Xfer.Enabled {
			files = append(files, other.ID)
		}
	}
	item["linkedFrom"], item["xferFrom"] = linked, files
	if view.SetupVersion >= 1 {
		item["agents"], item["agentsBroken"] = view.Agents, view.AgentsBroken
	}
	if c.State == "running" || c.State == "stopped" {
		mode, list, e := z.manager.StationInventory(c.ID)
		pol, pe := z.manager.ComputeStatus(c.ID)
		if pe == nil {
			if !pol.Enabled {
				item["computeDisabled"] = true
			}
			if pol.MaxStations != 3 {
				item["stationLimit"] = pol.MaxStations
			}
		}
		if e == nil {
			item["stationMode"] = mode
		}
		var info row
		if z.legacyV20 && len(list) > 0 {
			online, paused := 0, 0
			for _, st := range list {
				if st.Online {
					online++
					if st.Paused {
						paused++
					}
				}
			}
			info = row{"paired": true, "online": online > 0, "paused": online > 0 && paused == online, "waiting": false}
		} else if !z.legacyV20 && e == nil && pe == nil && pol.Enabled {
			// Reading all slots for a badge must not mark the event as a
			// station-status command or change its recorded slot-list mode.
			view := zoneSession{manager: z.manager, now: z.now, telemetry: z.telemetry}
			if report, err := view.stationView(c.ID); err == nil {
				info = computeBadge(report)
			}
		}
		if info != nil && e == nil {
			// Editable inventory and authorization stay separate from
			// observed gateway status, including when a station is offline.
			for i := range list {
				list[i].Jobs = nil
			}
			info["taskEnabled"], info["stations"], info["mode"] = len(pol.Set) > 0, list, mode
			// Keep the host-wide grant independent of a single owner's local choice.
			var blocked []int
			for _, st := range list {
				d, err := z.manager.DesktopStation(c.ID, st.Slot)
				if err == nil && d.Configured && !slices.Contains(d.Status.Mine, "task") {
					blocked = append(blocked, st.Slot)
				}
			}
			if len(blocked) > 0 {
				info["localTaskDisabled"] = blocked
			}
			item["compute"] = info
		}
	}
	return item
}
func panelOK(n int, data any) row {
	return row{"action": "panel-api", "status": 200, "ok": true, "completed": n, "data": data}
}
func (z *zoneSession) collection(a *panelRequest) row {
	return z.createWithPair(a, nil)
}

func (z *zoneSession) createWithPair(a *panelRequest, fixture *pairFixture) row {
	m := z.manager
	if a.Method == "GET" {
		records := m.List()
		out := make([]row, 0, len(records))
		for _, rec := range records {
			out = append(out, z.panelItem(rec, records))
		}
		return panelOK(0, out)
	}
	if a.Method != "POST" {
		return panelFailure(404, "NOT_FOUND", 0)
	}
	d, err := workspace.ParsePanelCreate(a.Body)
	if err != nil || fixture != nil && (!d.AutoPair || d.Request.Role != workspace.Comm) {
		return panelFailure(400, "BAD_REQUEST", 0)
	}
	host, e := m.HostInventory()
	if e != nil {
		return panelFailure(409, "PRECONDITION", 0)
	}
	cap := host.Capacity
	need := d.Request.MemoryMB
	if need == 0 {
		need = cap.DefaultMemoryMB
	}
	if d.Request.Role == workspace.Comm {
		if cap.MaxShared != nil && cap.SharedRunning >= *cap.MaxShared || cap.MemAvailableMB != nil && *cap.MemAvailableMB < need*5/6+512 {
			return panelFailure(409, "PRECONDITION", 0)
		}
	} else if cap.MemAllocatableMB != nil && need > *cap.MemAllocatableMB {
		return panelFailure(409, "PRECONDITION", 0)
	}
	rec, e := m.Allocate(d.Request)
	if e != nil {
		switch e {
		case workspace.ErrInvalid:
			return panelFailure(400, "BAD_REQUEST", 0)
		case workspace.ErrCapacity:
			return panelFailure(409, "NO_RESOURCE", 0)
		default:
			return panelFailure(409, "PRECONDITION", 0)
		}
	}
	id := rec.ID
	z.names[id] = d.Name
	n := 1
	// A failed preparation preserves the reservation for recovery.
	commands := []string{"provision"}
	if d.Identity != "" {
		commands = append(commands, "set-identity")
	}
	for _, cmd := range append(commands, "setup", "start") {
		q := adminInput{Argv: []string{cmd, id}}
		if cmd == "set-identity" {
			q.Payload = json.RawMessage(d.Identity)
		}
		r := z.admin(&q)
		if r["ok"] != true {
			if cmd == "start" && rec.Role == workspace.Work && r["code"] == 4 {
				break
			}
			out := panelFailure(409, "STEP_FAILED", n)
			out["id"], out["step"] = id, cmd
			return out
		}
		n++
	}
	if d.AutoPair {
		n += z.beginPair(id, fixture)
		if z.comm == id {
			z.wechat.SetReady(z.ingressReady())
		}
	}
	result, _ := m.Get(id)
	if rec.Role == workspace.Comm && result.Xfer != nil && *result.Xfer == (workspace.Xfer{}) {
		z.rememberNewComm(id, rec.Target)
	}
	out := panelOK(n, z.panelItem(result, m.List()))
	out["status"] = 202
	return out
}

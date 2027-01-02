package main

import (
	"encoding/json"
	"wscompute/workspace"
)

type panelRequest struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty"`
}

func panelFailure(status int, code string, n int) row {
	return row{"action": "panel-api", "ok": false, "status": status, "code": code, "completed": n}
}

// Preflight all commands before changing a link.
func (z *zoneSession) preflightPanel(c workspace.Command) row {
	if c.ID == "" {
		return nil
	}
	rec, ok := z.manager.Get(c.ID)
	if !ok {
		return panelFailure(404, "NOT_FOUND", 0)
	}
	pre := panelFailure(409, "PRECONDITION", 0)
	switch c.Name {
	case "link", "pair-offer":
		if rec.State == "destroyed" && c.Name == "pair-offer" {
			return panelFailure(404, "NOT_FOUND", 0)
		}
		if rec.State != "running" || z.orcaRuntime.Down(c.ID) {
			return pre
		}
	case "set-component":
		if c.Component == "wxbridge" && rec.Role != workspace.Comm || c.Component == "rdp" && c.Option == "on" && !rec.Components["desktop"] {
			return pre
		}
	case "wxbridge-mode", "set-contacts":
		if rec.Role != workspace.Comm {
			return pre
		}
	case "orcalink", "filelink":
		if rec.Role != workspace.Comm {
			return pre
		}
		if c.Option != "remove" {
			work, ok := z.manager.Get(rec.Target)
			if !ok || work.Role != workspace.Work || rec.State != "running" || work.State != "running" || c.Name == "filelink" && !work.Components["files"] {
				return pre
			}
		}
	case "compute", "agent", "repair-agents":
		if rec.Role != workspace.Work {
			return pre
		}
	}
	return nil
}

func panelStepFailure(name string) bool {
	switch name {
	case "provision", "destroy", "rdp-password", "set-egress", "clear-egress", "test-egress", "mihomo",
		"orca-runtime", "set-open-ports", "link", "pair-offer":
		return true
	}
	return false
}

// This is synchronous playback. "completed" counts successful commands.
// No listener, remote client or external process is needed.
func (z *zoneSession) panelAPI(a *panelRequest) row {
	return z.panelAPIWithEdit(a, nil)
}

func (z *zoneSession) panelAPIWithEdit(a *panelRequest, expected *workspace.PanelStationEdit) row {
	if result := z.desktopRequest(a, expected); result != nil {
		return result
	}
	if a.Method == "GET" {
		v, e := z.manager.PreviewClient(a.Path)
		switch e {
		case nil:
			if len(a.Body) != 0 {
				return panelFailure(400, "BAD_REQUEST", 0)
			}
			return row{"action": "panel-api", "ok": true, "status": 200, "completed": 0, "data": v}
		case workspace.ErrInvalid:
			return panelFailure(400, "BAD_REQUEST", 0)
		case workspace.ErrState:
			return panelFailure(409, "PRECONDITION", 0)
		}
	}
	if a.Path == "/api/workspaces" {
		return z.collection(a)
	}
	steps, err := z.planPanel(a)
	if err == workspace.ErrCapacity {
		return panelFailure(409, "NO_RESOURCE", 0)
	}
	if err == workspace.ErrPortUnavailable {
		return panelFailure(503, "UNAVAILABLE", 0)
	}
	if err == workspace.ErrPortObservation {
		return panelFailure(500, "STEP_FAILED", 0)
	}
	if err == workspace.ErrNotFound {
		return panelFailure(404, "NOT_FOUND", 0)
	}
	if err != nil || len(steps) == 0 {
		return panelFailure(400, "BAD_REQUEST", 0)
	}
	for _, s := range steps {
		c, e := workspace.ParseCommand(s.Argv)
		if e != nil {
			return panelFailure(400, "BAD_REQUEST", 0)
		}
		if c.Name == "destroy" {
			name, _, err := workspace.PanelRemoval(a.Body)
			if err != nil || z.names[c.ID] != name {
				return panelFailure(400, "BAD_REQUEST", 0)
			}
		}
		if failure := z.preflightPanel(c); failure != nil {
			return failure
		}
	}
	var data any
	for i, s := range steps {
		r := z.admin(&adminInput{Argv: s.Argv, Payload: s.Payload})
		if r["ok"] != true {
			if s.Argv[0] == "pair-offer" && r["step"] == "Orca 版本" {
				return panelFailure(409, "ORCA_OLD", i)
			}
			if r["code"] == 6 && panelStepFailure(s.Argv[0]) {
				failure := panelFailure(500, "STEP_FAILED", i)
				if r["changed"] == true {
					failure["changed"] = true
				}
				return failure
			}
			// A mode update has already committed. A subsequent status
			// failure only loses the fresh status, not the update.
			if i == 1 && s.Argv[0] == "compute" && s.Argv[1] == "status" {
				return row{"action": "panel-api", "ok": true, "status": 200, "completed": i, "data": z.panelCompute(s.Argv[2], nil)}
			}
			if r["changed"] == true {
				v := panelFailure(409, "STEP_FAILED", i)
				v["changed"] = true
				return v
			}
			switch r["code"] {
			case 2:
				return panelFailure(400, "BAD_REQUEST", i)
			case 4:
				return panelFailure(409, "NO_RESOURCE", i)
			case 7:
				return panelFailure(404, "NOT_FOUND", i)
			default:
				return panelFailure(409, "PRECONDITION", i)
			}
		}
		data = r["data"]
		if v, ok := data.(workspace.OrcaRuntimeUpdate); ok {
			data = row{"started": v.Started, "to": v.To, "restart": v.Restart}
		}
		if s.Argv[0] == "status" {
			rec, _ := z.manager.Get(s.Argv[1])
			data = z.panelItem(rec, z.manager.List())
		}
		if s.Argv[0] == "compute" && s.Argv[1] == "status" {
			report := data.(workspace.ComputeStatus)
			if a.Method == "GET" && !z.replaying {
				report = z.liveTransfers(report)
			}
			data = panelStationView(report)
		}
	}
	return row{"action": "panel-api", "ok": true, "status": 200, "completed": len(steps), "data": data}
}

func panelStationView(v workspace.ComputeStatus) row {
	out := row{"id": v.ID, "enabled": v.Enabled, "server": v.Server, "set": v.Set, "station": v.Station, "effective": v.Effective, "paired": v.Paired, "online": v.Online, "paused": v.Paused, "waiting": false, "version": nil, "pendingExpires": nil, "rttMs": nil, "since": nil, "lastOnline": nil, "lastXfer": nil, "mode": v.Mode, "maxStations": v.MaxStations}
	panelTelemetry(out, v.TelemetryFields, v.Online, v.Waiting, true)
	list := make([]row, 0, len(v.Stations))
	for _, s := range v.Stations {
		list = append(list, row{"slot": s.Slot, "label": s.Label, "paired": s.Paired, "waiting": false, "online": s.Online, "paused": s.Paused, "version": nil, "expires": s.Expires, "expired": s.Expired, "lastOnline": nil, "pendingExpires": nil, "effective": s.Effective})
		panelTelemetry(list[len(list)-1], s.TelemetryFields, s.Online, s.Waiting, false)
	}
	out["stations"] = list
	return out
}

// The earlier release recorded a selected-station projection instead of all
// three slots. Keep the exact representation for validation of old histories.
// Only surface fields present in the panel projection. Missing runtime
// telemetry stays empty, and station job descriptions never enter the view.
func (z *zoneSession) panelCompute(id string, selected *workspace.Station) row {
	tiers := []int{}
	out := row{"id": id, "enabled": true, "server": tiers, "set": tiers, "station": tiers, "effective": tiers,
		"paired": false, "online": false, "waiting": false, "paused": false, "version": nil,
		"pendingExpires": nil, "rttMs": nil, "since": nil, "lastOnline": nil, "lastXfer": nil}
	if selected == nil {
		return out
	}
	mode, rows, err := z.manager.StationInventory(id)
	if err != nil {
		return out
	}
	out["mode"] = mode
	out["maxStations"] = 3
	out["paired"] = true
	out["online"] = selected.Online
	out["paused"] = selected.Paused
	list := make([]row, 0, len(rows))
	for _, s := range rows {
		list = append(list, row{"slot": s.Slot, "label": s.Label, "paired": true, "waiting": false, "online": s.Online,
			"paused": s.Online && s.Paused, "version": nil, "expires": nil, "expired": s.Expired, "lastOnline": nil,
			"pendingExpires": nil, "effective": tiers})
	}
	out["stations"] = list
	return out
}

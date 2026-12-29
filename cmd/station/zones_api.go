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

// This is synchronous playback. "completed" counts successful commands.
// No listener, remote client or external process is needed.
func (z *zoneSession) panelAPI(a *panelRequest) row {
	if a.Path == "/api/workspaces" {
		return z.collection(a)
	}
	steps, err := workspace.PlanPanel(a.Method, a.Path, a.Body)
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
		if s.Argv[0] == "status" {
			rec, _ := z.manager.Get(s.Argv[1])
			data = z.panelItem(rec, z.manager.List())
		}
		if s.Argv[0] == "compute" && s.Argv[1] == "status" {
			current := data.(workspace.Station)
			data = z.panelCompute(s.Argv[2], &current)
		}
	}
	return row{"action": "panel-api", "ok": true, "status": 200, "completed": len(steps), "data": data}
}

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

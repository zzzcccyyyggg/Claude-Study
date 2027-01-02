package main

import (
	"errors"
	"regexp"
	"slices"

	"wscompute/station"
	"wscompute/workspace"
)

// A host can have three paired computers per work area. Prefix the desktop
// paths locally so saving slot 2 never changes the currently selected slot.
var desktopRoute = regexp.MustCompile("^/api/workspaces/(ws[0-9]{2,3})/stations/([123])/(state|settings|connection)$")

func (z *zoneSession) desktopRequest(a *panelRequest, expected *workspace.PanelStationEdit) row {
	path := desktopRoute.FindStringSubmatch(a.Path)
	if path == nil {
		return nil
	}
	id, slot, op := path[1], int(path[2][0]-'0'), path[3]
	var state workspace.DesktopStation
	var err error
	if op == "state" && a.Method == "GET" && len(a.Body) == 0 {
		state, err = z.manager.DesktopStation(id, slot)
	} else if op != "state" && a.Method == "POST" && len(a.Body) > 0 && len(a.Body) <= 4096 {
		state, err = z.manager.UpdateDesktopIfCurrent(id, slot, op, a.Body, z.now, expected)
	} else {
		return panelFailure(400, "BAD_REQUEST", 0)
	}
	if err != nil {
		switch {
		case errors.Is(err, workspace.ErrStaleStation):
			return panelFailure(409, "STALE_STATION", 0)
		case errors.Is(err, workspace.ErrInvalid):
			return panelFailure(400, "BAD_REQUEST", 0)
		case errors.Is(err, workspace.ErrNotFound):
			return panelFailure(404, "NOT_FOUND", 0)
		default:
			return panelFailure(409, "PRECONDITION", 0)
		}
	}
	if op == "state" {
		return panelOK(0, state)
	}
	z.discardLiveObservation(id, slot)
	if state.Configured && !z.replaying {
		for _, r := range z.routes {
			s := r.slots[slot]
			if r.work != id || s == nil {
				continue
			}
			if !slices.Contains(state.Status.Effective, "native") {
				s.resetPortStream()
			}
			// A worker which cannot accept the new owner policy must not retain
			// the old rights. Pending receipts stay bound to their original job.
			if err = s.applyPreferences(state.Settings); err != nil {
				s.close()
				delete(r.slots, slot)
			}
		}
	}
	return panelOK(1, state)
}

func (s *localSlot) applyPreferences(cfg station.Settings) error {
	if s.proxy != nil {
		_, err := s.remote(stationCall{Op: "preferences", Preferences: &cfg}, nil)
		return err
	}
	return s.gateway.ApplyLocalPreferences(cfg)
}

func (z *zoneSession) configureDesktop(s *localSlot, slot int) error {
	desktop, e := z.manager.DesktopStation(z.work, slot)
	if e != nil {
		return e
	}
	if desktop.Configured {
		return s.applyPreferences(desktop.Settings)
	}
	return nil
}

// A stale simulated status reply may carry the old limits, or online=true.
// It cannot undo a local pause, reconnect a computer, or grant a task.
func (z *zoneSession) applyDesktopReport(view *workspace.ComputeStatus) {
	view.Stations = slices.Clone(view.Stations)
	for i := range view.Stations {
		v := &view.Stations[i]
		if !v.Paired {
			continue
		}
		d, e := z.manager.DesktopStation(view.ID, v.Slot)
		if e != nil || !d.Configured {
			continue
		}
		v.Online = v.Online && d.Status.Online
		v.Paused = v.Online && (v.Paused || d.Status.Paused)
		if !v.Online || v.Paused || v.Expired {
			v.Effective = []string{}
		}
		if !v.Online {
			v.Workload = nil
			v.LimitMB = nil
		} else {
			// Match the worker's preference units, keeping actual usage separate.
			limit := int64(d.Settings.FolderGB) * 1024
			v.LimitMB = &limit
		}
		if w := v.Workload; w != nil {
			copy := *w
			copy.MaxJobs, copy.CPUPercent, copy.MemoryMB = d.Settings.MaxJobs, d.Settings.CPUPercent, d.Settings.MemoryMB
			v.Workload = &copy
		}
		if v.Slot == 1 {
			view.Online, view.Paused, view.Effective = v.Online, v.Paused, slices.Clone(v.Effective)
			view.Workload, view.LimitMB = v.Workload, v.LimitMB
			if !v.Online {
				view.Station = []string{}
			}
		}
	}
}

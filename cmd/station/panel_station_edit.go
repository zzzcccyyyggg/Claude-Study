package main

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"regexp"
	"slices"

	"wscompute/station"
	"wscompute/workspace"
)

const (
	stationEditHeader     = "X-Local-Station-Edit"
	stationActivityHeader = "X-Local-Station-Activity"
)

var stationEditFormat = regexp.MustCompile("^[A-Z2-7]{26}$")

var stationActivityFormat = regexp.MustCompile("^(unknown|[0-9]{1,6},[0-9]{1,6},[0-9]{1,6})$")

// A demo reconnect reports reachability for a single previously paired
// station. Build the full historical input here, never from a browser's
// copy of the other rows. Called with p.mu held after the label check.
func (p *localPanel) onlineEvent(key stationEditKey) (zoneInput, bool) {
	d, err := p.z.manager.DesktopStation(key.work, key.slot)
	if err != nil || d.Status.Online || d.Settings.Disconnected || d.Expired {
		return zoneInput{}, false
	}
	mode, rows, err := p.z.manager.StationInventory(key.work)
	if err == nil {
		for i := range rows {
			if rows[i].Slot == key.slot {
				rows[i].Online = true
				return zoneInput{Op: "stations", ID: key.work, Mode: mode, Stations: &rows}, true
			}
		}
	}
	return zoneInput{}, false
}

type stationEditContext struct{}

type stationEditKey struct {
	work string
	slot int
}

type stationEditTag struct {
	comm       string
	allocation uint32
	snapshot   workspace.PanelStationEdit
	label      string
}

// The panel serializes browser actions and host refreshes under p.mu. Keep
// this label entirely out of panelRequest, native files and recorded events.
func (p *localPanel) stationEditSnapshot(key stationEditKey) (stationEditTag, bool) {
	snapshot, ok := p.z.manager.PanelStationSnapshot(key.work, key.slot)
	tag := stationEditTag{snapshot: snapshot}
	if p.z.zoneRoute != nil {
		tag.comm, tag.allocation = p.z.comm, p.z.allocation
	}
	return tag, ok
}

func (tag stationEditTag) same(current stationEditTag) bool {
	return tag.comm == current.comm && tag.allocation == current.allocation && tag.snapshot.Same(current.snapshot)
}

func (p *localPanel) currentStationEdit(key stationEditKey, label string) *workspace.PanelStationEdit {
	tag, ok := p.stationEdits[key]
	if !ok || tag.label != label {
		return nil
	}
	current, ok := p.stationEditSnapshot(key)
	if !ok || !tag.same(current) {
		delete(p.stationEdits, key)
		return nil
	}
	return &tag.snapshot
}

// A plain legacy POST still invalidates any open form. A GET does not
// invalidate another tab just because it read the same preferences.
func (p *localPanel) projectStationEdit(h http.Header, d workspace.DesktopStation, write, marked bool) {
	key := stationEditKey{d.ID, d.Slot}
	if write {
		delete(p.stationEdits, key)
		if !marked {
			return
		}
		delete(p.computeCache.entries, d.ID)
	}
	current, ok := p.stationEditSnapshot(key)
	if !ok || !current.snapshot.Matches(d) {
		return // Never bind a response to preferences it did not show.
	}
	if p.stationEdits == nil {
		p.stationEdits = make(map[stationEditKey]stationEditTag)
	}
	tag, found := p.stationEdits[key]
	if !found || !tag.same(current) {
		current.label = rand.Text()[:26]
		tag = current
		p.stationEdits[key] = tag
	}
	h.Set(stationEditHeader, tag.label)
	h.Set(stationActivityHeader, p.stationActivity(d))
}

// Count the latest visible fixed-job snapshots, not chat receipts or the
// aggregate status of slot one. Each chat route can own a distinct queue.
// This read must never start a worker, send a command or prune job history.
func (p *localPanel) stationActivity(d workspace.DesktopStation) string {
	const unknown = "unknown"
	if d.Expired || !d.Status.Online || d.Status.Paused || !slices.Contains(d.Status.Effective, "task") {
		return unknown
	}
	seen := make(map[*localSlot]bool)
	running, queued, cancelling := 0, 0, 0
	for _, route := range p.z.routes {
		if route.work != d.ID {
			continue
		}
		s := route.slots[d.Slot]
		if s == nil || seen[s] {
			continue
		}
		seen[s] = true
		// A supervisor proxy requires an exchange. A VM report mixes
		// guest and fixed work. Neither is an unambiguous local sample.
		if s.proxy != nil || s.vmEnabled {
			return unknown
		}
		st := s.gateway.LocalStatus()
		if !st.Online || st.Paused || st.Workload == nil || !slices.Contains(st.Effective, "task") ||
			st.Queue < 0 || st.Queue > station.FixedHistory-len(st.Workload.Running) {
			return unknown
		}
		queued += st.Queue
		for _, job := range st.Workload.Running {
			switch job.State {
			case "running":
				running++
			case "cancelling":
				cancelling++
			default:
				return unknown
			}
		}
	}
	if len(seen) == 0 {
		return unknown
	}
	return fmt.Sprintf("%d,%d,%d", running, queued, cancelling)
}

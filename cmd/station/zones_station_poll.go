package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/workspace"
)

// The host timer supplies a single batch of gateway replies. It is not a
// new command on the station wire. Only an actual reading can refresh a
// timestamp. Reusing a previous live body would keep a dead worker online.
type stationPoll struct {
	ID          string           `json:"id"`
	Slot        int              `json:"slot"`
	Body        *stationPollBody `json:"body,omitempty"`
	WriteFailed bool             `json:"writeFailed,omitempty"`
}
type stationPollBody struct {
	Online   bool            `json:"online"`
	LastXfer json.RawMessage `json:"last_xfer,omitempty"`
}
type compatPoll struct {
	workspace.FWFixture
	LinkInventory json.RawMessage `json:"linkInventory,omitempty"`
	// Only a bounded local installation observation can change policy.
	// Missing and empty are distinct, as in the installation file.
	HostLimits         *string  `json:"hostLimits,omitempty"`
	CommWriteFailed    []string `json:"commWriteFailed,omitempty"`
	ComputeWriteFailed []string `json:"computeWriteFailed,omitempty"`
	// Absent means ask the existing local workers. An explicit, even empty,
	// batch is a complete observation and never touches a worker.
	ComputeSeen []stationPoll `json:"computeSeen,omitempty"`
}

func parseCompatPoll(raw json.RawMessage) (compatPoll, error) {
	var q compatPoll
	if len(raw) == 0 {
		return q, nil
	}
	if station.DecodeStrict(raw, &q) != nil || !nativeUnique(json.NewDecoder(bytes.NewReader(raw)), 0, false) || len(q.ComputeSeen) > 8*3 {
		return compatPoll{}, workspace.ErrInvalid
	}
	if err := q.checkRefreshFields(raw); err != nil {
		return compatPoll{}, err
	}
	if q.LinkInventory != nil {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields["linkInventory"] == nil {
			return compatPoll{}, workspace.ErrInvalid
		}
		for name := range fields {
			if strings.EqualFold(name, "links") || (strings.EqualFold(name, "linkInventory") && name != "linkInventory") {
				return compatPoll{}, workspace.ErrInvalid
			}
		}
		if _, err := workspace.ParseLinkReconcileInput(q.LinkInventory); err != nil {
			return compatPoll{}, workspace.ErrInvalid
		}
	}
	var occupied [8][3]bool
	for _, r := range q.ComputeSeen {
		if len(r.ID) != 4 || r.ID[:3] != "ws0" || r.ID[3] < '1' || r.ID[3] > '8' || r.Slot < 1 || r.Slot > 3 {
			return compatPoll{}, workspace.ErrInvalid
		}
		used := &occupied[r.ID[3]-'1'][r.Slot-1]
		if *used {
			return compatPoll{}, workspace.ErrInvalid
		}
		*used = true
	}
	return q, nil
}

func stationStatusRead(q zoneInput) bool {
	if q.Op != "admin" || q.Admin == nil || q.API != nil || len(q.Admin.Payload) != 0 {
		return false
	}
	argv := q.Admin.Argv
	return len(argv) == 3 && argv[0] == "compute" && argv[1] == "status"
}

// Status queries see a transfer immediately, including a still temporary
// upload. The periodic poll, not a read, commits that information to seen.
func (z *zoneSession) liveTransfers(report workspace.ComputeStatus) workspace.ComputeStatus {
	for _, p := range z.pollGateways(report.ID) {
		for i := range report.Stations {
			r := &report.Stations[i]
			if r.Slot != p.Slot || !r.Paired || !r.Online {
				continue
			}
			r.LastOnline = z.now.UTC().Truncate(time.Second).Format(time.RFC3339)
			if len(p.Body.LastXfer) > 0 {
				var x proto.XferStat
				if json.Unmarshal(p.Body.LastXfer, &x) == nil {
					r.LastXfer = &x
				}
			}
			if r.Slot == 1 {
				report.LastOnline, report.LastXfer = r.LastOnline, r.LastXfer
			}
		}
	}
	return report
}

func (z *zoneSession) pollGateways(work string) []stationPoll {
	// Several chat routes can share a workspace. Deduplicate by station and
	// pick the newest valid transfer, using stable route order to break ties.
	type key struct {
		id   string
		slot int
	}
	replies := map[key]*proto.XferStat{}
	for _, id := range slices.Sorted(maps.Keys(z.routes)) {
		route := z.routes[id]
		if work != "" && route.work != work {
			continue
		}
		host, err := z.manager.ComputeStatus(route.work)
		if err != nil || !host.Enabled {
			continue
		}
		for _, s := range host.Stations {
			w := route.slots[s.Slot]
			if !s.Paired || !s.Online || s.Expired || w == nil {
				continue
			}
			v := w.liveStatus()
			if !v.Online {
				continue
			}
			k := key{route.work, s.Slot}
			x := v.LastXfer
			if x != nil {
				x = workspace.ReadTelemetrySeen(nativeJSON(workspace.TelemetrySeen{LastXfer: x})).LastXfer
			}
			if prior, ok := replies[k]; !ok || x != nil && (prior == nil || x.At > prior.At) {
				replies[k] = x
			}
		}
	}
	var out []stationPoll
	for k, x := range replies {
		body := &stationPollBody{Online: true}
		if x != nil {
			body.LastXfer = nativeJSON(x)
		}
		out = append(out, stationPoll{ID: k.id, Slot: k.slot, Body: body})
	}
	return out
}

func (z *zoneSession) pollChanges(observations []stationPoll, after *workspace.HostProfile) []stationPoll {
	index := make(map[string][4]stationPoll)
	for _, reading := range observations {
		if reading.WriteFailed || reading.Body == nil || !reading.Body.Online {
			continue
		}
		slots := index[reading.ID]
		slots[reading.Slot] = reading
		index[reading.ID] = slots
	}
	var changes []stationPoll
	for _, id := range slices.Sorted(maps.Keys(index)) {
		status, err := z.manager.ComputeStatus(id)
		if err != nil || after == nil && !status.Enabled || after != nil && !after.Compute {
			continue
		}
		for _, item := range index[id] {
			if item.Body == nil {
				continue
			}
			next, changed := workspace.NextTelemetrySeen(z.now, nativeJSON(item.Body), z.stationSeen(id, item.Slot))
			if !changed {
				continue
			}
			// Journal only the typed transfer, never an unrecognized measurement
			// or the rest of a worker status (which can contain running jobs).
			item.Body = &stationPollBody{Online: true}
			if next.LastXfer != nil {
				item.Body.LastXfer = nativeJSON(next.LastXfer)
			}
			changes = append(changes, item)
		}
	}
	return changes
}

// Resolve and bound this observation before the normal budget check. A
// no-op poll keeps its original read-only behavior, including at capacity.
func (z *zoneSession) prepareStationPoll(q zoneInput) (zoneInput, bool) {
	if q.Op != "admin" || q.Admin == nil || len(q.Admin.Argv) != 1 || q.Admin.Argv[0] != "fw-compat" || q.API != nil {
		return q, false
	}
	batch, err := parseCompatPoll(q.Admin.Payload)
	if err != nil {
		return q, false
	}
	profile, err := z.prepareHostRefresh(&batch)
	if err != nil {
		return q, false
	}
	live := batch.ComputeSeen == nil
	if live && (profile == nil || profile.Compute) {
		batch.ComputeSeen = z.pollGateways("")
	}
	batch.ComputeSeen = z.pollChanges(batch.ComputeSeen, profile)
	a := *q.Admin
	a.Payload = nativeJSON(batch)
	if batch.LinkInventory != nil {
		// The embedded legacy struct emits "links":{} even when omitted.
		// Keep the two mutually exclusive input forms distinct on replay.
		var fields map[string]json.RawMessage
		if json.Unmarshal(a.Payload, &fields) != nil {
			return q, false
		}
		delete(fields, "links")
		a.Payload = nativeJSON(fields)
	}
	q.Admin = &a
	return q, live && len(batch.ComputeSeen) != 0
}

// A real poll can supersede the transfer cached in an earlier job status.
// A synthetic inspection only exercises the seen files and must not edit
// the independently supplied live display. Neither path recreates workers.
func (z *zoneSession) refreshPolledTransfers(q zoneInput) bool {
	if q.Op != "admin" || q.API != nil || q.Admin == nil || !slices.Equal(q.Admin.Argv, []string{"fw-compat"}) {
		return false
	}
	f, err := parseCompatPoll(q.Admin.Payload)
	if err != nil || len(f.ComputeSeen) == 0 {
		return false
	}
	for _, item := range f.ComputeSeen {
		if item.WriteFailed || item.Body == nil || !item.Body.Online {
			return false
		}
		seen := workspace.ReadTelemetrySeen(z.stationSeen(item.ID, item.Slot))
		if seen.LastOnline != z.now.UTC().Truncate(time.Second).Format(time.RFC3339) {
			return false
		}
		if seen.LastXfer != nil {
			z.capturePCTransfer(item.ID, item.Slot, seen.LastXfer)
		}
	}
	return true
}

func pollIsReadOnly(a *adminInput) bool {
	p, err := parseCompatPoll(a.Payload)
	return err != nil || len(p.ComputeSeen) == 0 && p.HostLimits == nil
}

func (z *zoneSession) pollAndCheck(raw json.RawMessage) (workspace.FWCompatReport, error) {
	f, err := parseCompatPoll(raw)
	if err != nil {
		return workspace.FWCompatReport{}, err
	}
	report, err := z.manager.CheckFWCompat(f.FWFixture)
	if err != nil {
		return workspace.FWCompatReport{}, err
	}
	if f.LinkInventory != nil {
		input, err := workspace.ParseLinkReconcileInput(f.LinkInventory)
		if err != nil {
			return workspace.FWCompatReport{}, err
		}
		links, err := z.manager.ReconcileLinks(input)
		if err != nil {
			return workspace.FWCompatReport{}, err
		}
		report.OrcaLink = nil
		if !links.OK || links.Wanted+links.Removed+links.Added != 0 {
			report.OrcaLink = &links
		}
	}
	if f.HostLimits != nil {
		if err := z.refreshInstallation(f, &report); err != nil {
			return workspace.FWCompatReport{}, err
		}
	}
	for _, item := range z.pollChanges(f.ComputeSeen, nil) {
		q := z.telemetry[item.ID]
		i := slices.IndexFunc(q.Slots, func(v workspace.TelemetryObservation) bool { return v.Slot == item.Slot })
		if i < 0 {
			i = len(q.Slots)
			q.Slots = append(q.Slots, workspace.TelemetryObservation{Slot: item.Slot})
		}
		current := &q.Slots[i]
		next, _ := workspace.NextTelemetrySeen(z.now, nativeJSON(item.Body), current.Seen)
		current.Seen = nativeJSON(next)
		if z.telemetry == nil {
			z.telemetry = map[string]workspace.TelemetryFixture{}
		}
		z.telemetry[item.ID] = q
	}
	return report, nil
}

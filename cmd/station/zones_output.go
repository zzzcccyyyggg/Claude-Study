package main

import (
	"context"
	"maps"
	"slices"
	"time"
	"wscompute/orca"
	"wscompute/station"
	"wscompute/wxbridge"
	"wscompute/xfer"
)

// Only the workspace fixture publishes. It cannot choose a recipient.
type outputInput struct {
	Action string `json:"action"`
	Name   string `json:"name,omitempty"`
	Data   []byte `json:"data"`
	Fault  string `json:"fault,omitempty"`
}

type outputEntry struct {
	item                  xfer.Item
	digest, state, fileID string
	contacts, owners      []string
	fixed                 bool
	legacyPending         bool
}
type outputDirectory struct {
	clock   time.Time
	server  *xfer.Server
	poller  orca.OutputPoller
	entries map[string]*outputEntry
	started bool
	fault   string
	last    orca.OutputRound
}

func (e *outputEntry) meta() orca.FileMeta {
	return orca.FileMeta{Name: e.item.Name, Size: e.item.Size, ModifiedNS: e.item.MTimeNS}
}

// Freeze the publication roster. A new contact cannot inherit old outputs.
func (z *zoneSession) outputOwners(e *outputEntry) []string {
	if e.fixed {
		if e.legacyPending && len(e.owners) == 1 {
			// A pre-candidates export cannot prove who else was eligible.
			// A competing interval can veto delivery but cannot claim it.
			c, _ := z.manager.Get(z.comm)
			for _, p := range c.Contacts {
				if p.Name != e.owners[0] && z.activity.ActiveAt(p.Name, e.item.MTimeNS, z.now) {
					return nil
				}
			}
		}
		return e.owners
	}
	return z.activity.Owners(e.contacts, e.item.MTimeNS, z.now)
}
func (z *zoneSession) revokeOutputs(peer string) {
	if z.outputs == nil {
		return
	}
	for _, e := range z.outputs.entries {
		if !slices.Contains(e.contacts, peer) {
			continue
		}
		// Discard unresolved assignments instead of retargeting them.
		e.fixed = true
		e.owners = slices.DeleteFunc(e.owners, func(s string) bool { return s == peer })
		if len(e.owners) == 0 {
			e.state = "revoked"
		}
	}
}
func (z *zoneSession) outputClient() *xfer.Client {
	m, r := z.manager, z.zoneRoute
	return r.outputs.server.Client(func() error { return m.AuthorizeFiles(r.comm, r.work) })
}
func (z *zoneSession) outputView() row {
	items := []row{}
	out := row{"action": "workspace-output", "items": items, "comm": z.comm, "work": z.work}
	d := z.outputs
	if d == nil {
		return out
	}
	for _, name := range slices.Sorted(maps.Keys(d.entries)) {
		e := d.entries[name]
		items = append(items, row{"name": name, "size": e.item.Size, "state": e.state})
	}
	out["items"] = items
	out["failures"] = d.last.Failures
	out["next_seconds"] = max(0, int(d.last.Next.Sub(z.now)/time.Second))
	out["fault"] = d.fault
	return out
}

func (z *zoneSession) workspaceOutput(ctx context.Context, q zoneInput) (row, error) {
	v := q.Output
	if v == nil || q.Message != nil || q.Mode != "" || q.ID != "" || q.Answer != "" || q.Slot != 0 || q.Task != "" || q.Roster != nil || len(q.Params) != 0 || q.Zone != "" || q.Sequence != 0 || q.Seconds != 0 || q.Snapshot != nil || z.manager.AuthorizeFiles(z.comm, z.work) != nil || !z.ingressReady() || z.wechat.Mode() != "auto" {
		return nil, errNoTurn
	}
	d := z.outputs
	switch v.Action {
	case "list", "poll", "fault":
		if v.Name != "" || v.Data != nil || v.Action != "fault" && v.Fault != "" {
			return nil, errNoTurn
		}
		if v.Action == "list" {
			return z.outputView(), nil
		}
		if !validOutputFault(v.Fault, z.legacyOutput) {
			return nil, errNoTurn
		}
	case "seed", "put":
		// Previous histories may already contain an overlapping single
		// file. Preserve those exact records, but refuse new collisions.
		if v.Fault != "" || v.Data == nil || len(v.Data) > outputPayloadLimit ||
			z.legacyOutputCapacity && len(v.Data) > station.InlineBytes ||
			z.stationNameReserved(v.Name, !z.replaying) || !wxbridge.VisibleOutputName(v.Name) ||
			orca.ScreenSensitive(v.Name) || restrictedWorkspaceOutput(v.Name, v.Data) {
			return nil, errNoTurn
		}
	default:
		return nil, errNoTurn
	}
	if d == nil {
		d = &outputDirectory{entries: map[string]*outputEntry{}}
		server, e := z.newTransfer(func() time.Time { return d.clock })
		if e != nil {
			return nil, errNoTurn
		}
		d.server = server
		defer func() {
			if z.outputs != d {
				_ = server.Close()
			}
		}()
	}
	switch v.Action {
	case "poll":
		z.outputs = d
		z.pollOutputs(ctx)
	case "fault":
		z.outputs = d
		d.fault = v.Fault
	default:
		if v.Action == "seed" && d.started || v.Action == "put" && !d.started && d.last.Polled {
			return nil, errNoTurn
		}
		prev := d.entries[v.Name]
		if prev == nil && len(d.entries) >= 64 || prev != nil && prev.item.MTimeNS >= z.now.UnixNano() {
			return nil, errNoTurn
		}
		size := int64(len(v.Data))
		var baseline []orca.FileMeta
		for _, name := range slices.Sorted(maps.Keys(d.entries)) {
			e := d.entries[name]
			if name != v.Name {
				size += e.item.Size
			}
			if !d.started {
				baseline = append(baseline, e.meta())
			}
		}
		if size > outputPayloadLimit || z.legacyOutputCapacity && size > 2<<20 {
			return nil, errNoTurn
		}
		d.clock = z.now
		if d.server.Publish(v.Name, v.Data) != nil {
			return nil, errNoTurn
		}
		z.outputs = d
		if v.Action == "put" && !d.started {
			d.last = d.poller.Poll(z.now, baseline, "")
			d.started = true
		}
		e := &outputEntry{item: xfer.Item{Name: v.Name, Size: int64(len(v.Data)), MTimeNS: z.now.UnixNano()}, digest: digestFile(v.Data), state: "pending"}
		if v.Action == "seed" {
			e.state = "baseline"
		}
		roster, _ := z.manager.Get(z.comm)
		for _, c := range roster.Contacts {
			e.contacts = append(e.contacts, c.Name)
		}
		d.entries[v.Name] = e
		z.supersedeClaimSource(v.Name)
	}
	return z.outputView(), nil
}

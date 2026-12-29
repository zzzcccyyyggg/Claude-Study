package main

import (
	"reflect"
	"slices"
	"time"

	"wscompute/workspace"
)

const (
	createPairLimit  = 12
	createPairWait   = 10 * time.Second
	pairScanInterval = time.Minute
	pairHealWait     = 5 * time.Minute
)

// Only categorical observations are accepted. No external address, command,
// account or offer is part of the pairing fixture.
type pairFixture struct {
	Results     []string `json:"results,omitempty"`
	BusySeconds int      `json:"busy_seconds,omitempty"`
	AddFailed   bool     `json:"add_failed,omitempty"`
}

func (p *pairFixture) valid(create bool) bool {
	if p == nil || len(p.Results) > 32 || p.BusySeconds < 0 || p.BusySeconds > 3600 || create && p.BusySeconds != 0 {
		return false
	}
	if p.AddFailed {
		return create && len(p.Results) == 0
	}
	for _, code := range p.Results {
		switch code {
		case "retry", "stopped", "ok", "missing", "browser-only", "wrong-port":
		default:
			return false
		}
	}
	return len(p.Results) > 0 || p.BusySeconds > 0
}

type pairProgress struct {
	retryAt, lastHeal, busyUntil time.Time
	creation, heals              int
	last                         string
	results                      []string
}
type pairClock struct {
	nextScan time.Time
	byID     map[string]*pairProgress
	// A stored process restart resets the panel's in-memory timers. A
	// checkpoint/resume alone continues the logical session unchanged.
	restored, recordRestart, changed bool
}

func (c *pairClock) forID(id string) *pairProgress {
	if c.byID == nil {
		c.byID = map[string]*pairProgress{}
	}
	if c.byID[id] == nil {
		c.byID[id] = &pairProgress{}
	}
	return c.byID[id]
}
func (p *pairProgress) busy(now time.Time) bool {
	return p != nil && (!p.retryAt.IsZero() || now.Before(p.busyUntil))
}

func (z *zoneSession) pairEvent(q zoneInput) (row, error) {
	if z.legacyPair {
		return nil, errNoTurn
	}
	if q.Op == "panel-api" && q.API != nil && q.API.Method == "POST" && q.API.Path == "/api/workspaces" &&
		q.Pair.valid(true) && reflect.DeepEqual(q, zoneInput{Op: q.Op, API: q.API, Pair: q.Pair}) {
		return z.createWithPair(q.API, q.Pair), nil
	}
	if q.ID == "" || !reflect.DeepEqual(q, zoneInput{Op: q.Op, ID: q.ID, Pair: q.Pair}) {
		return nil, errNoTurn
	}
	c, ok := z.manager.Get(q.ID)
	if !ok || c.Role != workspace.Comm || !z.manager.ValidTarget(c.ID) {
		return nil, errNoTurn
	}
	switch q.Op {
	case "pair-fixture":
		if !q.Pair.valid(false) || !c.Link.Enabled || c.Link.Paired {
			return nil, errNoTurn
		}
		p := z.pairs.forID(c.ID)
		if q.Pair.BusySeconds > 0 && !p.retryAt.IsZero() {
			return nil, errNoTurn
		}
		if len(q.Pair.Results) > 0 {
			p.results = slices.Clone(q.Pair.Results)
		}
		if q.Pair.BusySeconds > 0 {
			p.busyUntil = z.now.Add(time.Duration(q.Pair.BusySeconds) * time.Second)
		}
	case "pair-status":
		if q.Pair != nil {
			return nil, errNoTurn
		}
	default:
		return nil, errNoTurn
	}
	p := z.pairs.byID[c.ID]
	if p == nil {
		p = &pairProgress{}
	}
	ms := func(t time.Time) int64 {
		d := t.Sub(z.now)
		if d <= 0 {
			return 0
		}
		return int64((d + time.Millisecond - 1) / time.Millisecond)
	}
	scan := z.pairs.nextScan
	if scan.IsZero() {
		scan = z.now.Add(pairScanInterval)
	}
	return row{"action": q.Op, "id": c.ID, "target": c.Target, "enabled": c.Link.Enabled, "paired": c.Link.Paired,
		"create_attempts": p.creation, "heal_attempts": p.heals, "last": p.last, "busy": p.busy(z.now),
		"retry_ms": ms(p.retryAt), "scan_ms": ms(scan), "cooldown_ms": ms(p.lastHeal.Add(pairHealWait))}, nil
}

// A creation's add is a separate grant. All retries and scans can only
// consume a previously enabled link. They never add a link or file grant.
func (z *zoneSession) beginPair(id string, fixture *pairFixture) int {
	if fixture != nil && fixture.AddFailed {
		z.pairs.forID(id).last = "add-failed"
		return 0
	}
	if z.manager.EnableLink(id) != nil {
		return 0
	}
	if z.legacyPair {
		if z.manager.Pair(id) == nil {
			return 2
		}
		return 1
	}
	p := z.pairs.forID(id)
	if fixture != nil {
		p.results = slices.Clone(fixture.Results)
	}
	if z.tryPair(id, z.now, true) {
		return 2
	}
	return 1
}

func (z *zoneSession) tryPair(id string, now time.Time, create bool) bool {
	c, ok := z.manager.Get(id)
	if !ok || c.Role != workspace.Comm || !c.Link.Enabled || c.Link.Paired || !z.manager.ValidTarget(id) {
		delete(z.pairs.byID, id)
		return false
	}
	w, _ := z.manager.Get(c.Target)
	p := z.pairs.forID(id)
	if create {
		p.creation++
		p.retryAt = time.Time{}
	} else {
		p.heals++
		p.lastHeal = now
	}
	p.last = "ok"
	switch {
	case c.State != "running" || w.State != "running":
		p.last = "stopped"
	case !z.runtimeReady(id, c.Target):
		p.last = "retry"
	case len(p.results) > 0:
		p.last, p.results = p.results[0], p.results[1:]
	}
	if p.last != "retry" && p.last != "stopped" {
		// Use the same restricted startup observations as the link preview.
		// A page alone, a missing offer or a foreign port cannot serve as
		// pairing evidence, even when both service records say running.
		access, e := z.manager.Access(c.Target, false, workspace.AccessFixture{
			Missing: p.last == "missing", BrowserOnly: p.last == "browser-only", WrongPort: p.last == "wrong-port",
		})
		if e == nil && access.Pairing && access.Port == w.Port && z.manager.Pair(id) == nil {
			p.results = nil
			z.pairs.changed = true
			return true
		}
		p.last = "retry"
	}
	if create && p.last == "retry" && p.creation < createPairLimit {
		p.retryAt = now.Add(createPairWait)
	}
	return false
}

func (z *zoneSession) scanPairs(at time.Time) {
	for _, c := range z.manager.List() {
		if c.Role != workspace.Comm || c.State != "running" || !c.Link.Enabled || c.Link.Paired || !z.manager.ValidTarget(c.ID) {
			continue
		}
		w, _ := z.manager.Get(c.Target)
		if w.State != "running" {
			continue
		}
		p := z.pairs.byID[c.ID]
		if p != nil && (p.busy(at) || !p.lastHeal.IsZero() && at.Sub(p.lastHeal) < pairHealWait) {
			continue
		}
		z.tryPair(c.ID, at, false)
	}
}

// The host timer is independent of the selected route, desktop, and chat
// mode. Process each crossed deadline once, including an exact boundary.
func (z *zoneSession) elapse(d time.Duration) {
	start := z.now
	z.now = z.now.Add(d)
	if z.legacyPair || d <= 0 {
		return
	}
	if z.pairs.nextScan.IsZero() {
		z.pairs.nextScan = start.Add(pairScanInterval)
	}
	for {
		at := z.pairs.nextScan
		for _, p := range z.pairs.byID {
			if !p.retryAt.IsZero() && p.retryAt.Before(at) {
				at = p.retryAt
			}
		}
		if at.After(z.now) {
			return
		}
		// When both deadlines coincide, the already-running creation is
		// still busy during this scan and cannot be paired twice.
		if at.Equal(z.pairs.nextScan) {
			z.scanPairs(at)
			z.pairs.nextScan = at.Add(pairScanInterval)
		}
		for id, p := range z.pairs.byID {
			if p.retryAt.Equal(at) {
				z.tryPair(id, at, true)
			}
		}
	}
}

func (z *zoneSession) publishPairing() {
	if z.pairs.changed {
		z.pairs.changed = false
		z.refreshBindings()
	}
}

// An explicit unlink cancels all outstanding observations. Retiring either
// endpoint invalidates the allocation even if the numeric ID is later reused.
func (z *zoneSession) prunePairs() {
	for id, p := range z.pairs.byID {
		c, ok := z.manager.Get(id)
		if !ok || c.Role != workspace.Comm || !z.manager.ValidTarget(id) {
			delete(z.pairs.byID, id)
			continue
		}
		if p.last == "add-failed" && !c.Link.Enabled {
			continue
		}
		if !c.Link.Enabled || p.last == "add-failed" {
			delete(z.pairs.byID, id)
		} else if c.Link.Paired {
			p.retryAt, p.busyUntil = time.Time{}, time.Time{}
			p.results = nil
		}
	}
}

func (z *zoneSession) hasPairTimers() bool {
	if len(z.pairs.byID) > 0 {
		return true
	}
	for _, c := range z.manager.List() {
		if c.Role == workspace.Comm && c.Link.Enabled && !c.Link.Paired && z.manager.ValidTarget(c.ID) {
			return true
		}
	}
	return false
}

func (z *zoneSession) restartPairing() {
	z.pairs.nextScan = z.now.Add(pairScanInterval)
	for id, p := range z.pairs.byID {
		// The remaining observations describe the fixture, not a live job.
		if len(p.results) > 0 {
			*p = pairProgress{results: p.results}
		} else {
			delete(z.pairs.byID, id)
		}
	}
}

func (z *zoneSession) pairBusy(a *panelRequest) bool {
	if a == nil || a.Method != "POST" || len(z.pairs.byID) == 0 {
		return false
	}
	steps, e := workspace.PlanPanel(a.Method, a.Path, a.Body)
	if e != nil || len(steps) == 0 {
		return false
	}
	cmd, e := workspace.ParseCommand(steps[0].Argv)
	if e != nil || !z.pairs.byID[cmd.ID].busy(z.now) {
		return false
	}
	// Only operations which the panel queues through the per-ID worker.
	switch cmd.Name {
	case "start", "stop", "provision", "setup", "destroy", "set-egress", "clear-egress", "set-identity",
		"clear-identity", "set-component", "orcalink", "filelink", "set-resources", "set-open-ports",
		"set-contacts", "set-port", "agent", "repair-agents":
		return true
	}
	return false
}

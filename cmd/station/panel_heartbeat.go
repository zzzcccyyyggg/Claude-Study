package main

import (
	"strings"
	"time"

	"wscompute/workspace"
)

// List and detail share the last filtered value. The wall clock controls
// the cache only. Heartbeat age belongs to the host's event clock.
type panelHeartbeat struct {
	route   *zoneRoute
	value   *workspace.BridgeStatus
	at      time.Time
	running bool
}

// Caller holds the panel lock. A list refresh shares the lifetime of the
// compute observations but cannot hold up a response from the other cache.
func (p *localPanel) heartbeatCard(item row, detail bool) {
	delete(item, "wxbridge")
	id, _ := item["id"].(string)
	rec, ok := p.z.manager.Get(id)
	if !ok || rec.Role != workspace.Comm || rec.State != "running" || item["state"] != "running" {
		return
	}
	if p.bridgeCache == nil {
		p.bridgeCache = map[string]*panelHeartbeat{}
	}
	e := p.bridgeCache[id]
	route := p.z.routes[id]
	if e == nil || e.route != route {
		e = &panelHeartbeat{route: route}
		p.bridgeCache[id] = e
	}
	c := &p.computeCache
	now := time.Now
	if p.enqueueBridge != nil {
		now = c.now
	}
	interval := 15 * time.Second
	if detail {
		interval = 3 * time.Second
	}
	if !e.running && (e.at.IsZero() || now().Sub(e.at) >= interval) {
		e.running = true
		read := func() {
			defer func() { e.running = false }()
			if c.stopped || p.bridgeCache[id] != e || p.z.routes[id] != route {
				return
			}
			current, exists := p.z.manager.Get(id)
			e.value = nil
			if exists && current.Role == workspace.Comm && current.User == rec.User && current.State != "destroyed" {
				// A request begun before a stop may still read the old file.
				raw := p.z.lastHeartbeat(current)
				e.value = workspace.FilterPanelHeartbeat(raw, p.z.now.Unix())
			}
			e.at = now()
		}
		if detail {
			read()
		} else {
			async := func() { p.mu.Lock(); defer p.mu.Unlock(); read() }
			if p.enqueueBridge != nil {
				p.enqueueBridge(async)
			} else {
				c.workers.Add(1)
				go func() { defer c.workers.Done(); async() }()
			}
		}
	}
	if e.value != nil {
		item["wxbridge"] = e.value
	}
}

// This layer runs after the command has committed. Cache contents and
// read timing can never become inputs to a stored job or a mode request.
func (p *localPanel) projectHeartbeats(method, path string, data any) {
	if p.computeCache.stopped {
		return
	}
	const collection = "/api/workspaces"
	if path == collection {
		if method == "GET" {
			items, _ := data.([]row)
			for _, item := range items {
				p.heartbeatCard(item, false)
			}
		} else if method == "POST" {
			item, _ := data.(row)
			id, _ := item["id"].(string)
			delete(p.bridgeCache, id)
			delete(item, "wxbridge")
		}
		return
	}
	rest, ok := strings.CutPrefix(path, collection+"/")
	if !ok {
		return
	}
	id, action, _ := strings.Cut(rest, "/")
	if method == "GET" && action == "" {
		if item, ok := data.(row); ok && item["id"] == id {
			p.heartbeatCard(item, true)
		}
	}
	if method == "POST" {
		switch action {
		case "destroy":
			delete(p.bridgeCache, id)
		case "wxbridge-mode":
			if e := p.bridgeCache[id]; e != nil {
				e.at = time.Time{}
			}
		}
	}
}

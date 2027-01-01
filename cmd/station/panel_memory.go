package main

import (
	"bytes"
	"encoding/json"

	"wscompute/station"
	"wscompute/workspace"
)

// A reading belongs to one running interval. Keep it out of the manager,
// persisted zone events and stdin projections. All access holds p.mu.
type panelMemory struct {
	reading     *workspace.MemoryReading
	transitions int
}

// The control-plane safeMemoryNow limit is narrower than the cgroup parser.
// ResourceStatus already checks both pressure averages and normalizes "max".
func panelMemoryReading(r *workspace.MemoryReading) *workspace.MemoryReading {
	const maxMB = 16 * 1024 * 1024
	if r == nil || r.UsedMB > maxMB || r.HighMB != nil && *r.HighMB > maxMB {
		return nil
	}
	return r
}

func (p *localPanel) observeMemory(body []byte) (row, int, string) {
	var fields map[string]json.RawMessage
	var id string
	if station.DecodeStrict(body, &fields) != nil || len(fields) != 2 || fields["sample"] == nil ||
		!nativeUnique(json.NewDecoder(bytes.NewReader(body)), 0, true) || json.Unmarshal(fields["id"], &id) != nil {
		return nil, 400, "BAD_REQUEST"
	}
	if _, err := workspace.ParseCommand([]string{"status", id}); err != nil {
		return nil, 400, "BAD_REQUEST"
	}
	m := p.z.manager
	rec, ok := m.Get(id)
	if !ok {
		return nil, 404, "NOT_FOUND"
	}
	if rec.Role != workspace.Work || rec.State != "running" {
		return nil, 409, "PRECONDITION"
	}
	var reading *workspace.MemoryReading
	if sample := fields["sample"]; !bytes.Equal(sample, []byte("null")) {
		status, err := m.ResourceStatus(id, sample)
		if err != nil {
			return nil, 400, "BAD_REQUEST"
		}
		reading = panelMemoryReading(status.MemoryNow)
	}
	// A malformed request never reaches this point. A successful status
	// observation with no usable data clears the previous snapshot.
	if reading == nil {
		delete(p.memoryCache, id)
	} else {
		if p.memoryCache == nil {
			p.memoryCache = make(map[string]panelMemory)
		}
		p.memoryCache[id] = panelMemory{reading, len(m.History(id))}
	}
	return row{"id": id, "memoryNow": reading}, 200, ""
}

func (p *localPanel) pruneMemory() {
	m := p.z.manager
	for id, cached := range p.memoryCache {
		rec, ok := m.Get(id)
		if !ok || rec.Role != workspace.Work || rec.State != "running" || len(m.History(id)) != cached.transitions {
			delete(p.memoryCache, id)
		}
	}
}

// Decorate only successful HTTP list and detail reads. In particular, a
// compute request also has an id, but must never receive a memory sample.
func (p *localPanel) projectMemory(path string, data any) {
	if len(p.memoryCache) == 0 {
		return
	}
	const collection = "/api/workspaces"
	add := func(item row) {
		id, _ := item["id"].(string)
		cached, ok := p.memoryCache[id]
		if !ok {
			return
		}
		// The allocation controls cache lifetime. A failed display state
		// alone hides the sample without ending the list's running interval.
		record, ok := item["record"].(row)
		if !ok {
			record = item
		}
		if record["role"] != workspace.Work || record["state"] != "running" || len(p.z.manager.History(id)) != cached.transitions {
			delete(p.memoryCache, id)
			return
		}
		if item["state"] == "running" {
			item["memoryNow"] = cached.reading
		}
	}
	switch v := data.(type) {
	case []row:
		if path == collection {
			for _, item := range v {
				add(item)
			}
		}
	case row:
		if id, ok := v["id"].(string); ok && path == collection+"/"+id {
			add(v)
		}
	}
}

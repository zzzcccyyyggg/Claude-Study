package main

import (
	"crypto/rand"
	"net/http"

	"wscompute/workspace"
)

const panelTargetHeader = "X-Local-Target-Allocation"

// One short-lived label per work allocation, shared by this panel's tabs.
// A cold import may restart the Manager's counter at the same number.
// Labels have no authority and never enter zone events or native state.
type panelTarget struct {
	manager    *workspace.Manager
	generation uint64
	label      string
}

// The caller holds p.mu throughout the list read or the entire create
// operation. This is the same lock used by retire, allocate and polling.
func (p *localPanel) projectTargets(h http.Header) {
	m := p.z.manager
	next := make(map[string]panelTarget)
	for id, generation := range m.PanelWorkAllocations() {
		tag := p.targets[id]
		if tag.manager != m || tag.generation != generation {
			tag = panelTarget{m, generation, rand.Text()}
		}
		next[id] = tag
		h.Set(panelTargetHeader+"-"+id, tag.label)
	}
	p.targets = next
}

// Never rely on the last list alone. Another tab could have replaced a
// work area since the most recent GET, even without reading the new list.
func (p *localPanel) currentTarget(id, label string) bool {
	tag, ok := p.targets[id]
	if !ok || tag.manager != p.z.manager || label != tag.label {
		return false
	}
	generation, ok := p.z.manager.PanelWorkAllocations()[id]
	return ok && generation == tag.generation
}

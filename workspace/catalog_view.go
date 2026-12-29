package workspace

import (
	"maps"
	"slices"
)

type catalogRow = map[string]any

func (s *catalogSource) count(name string) (int, bool) {
	members := map[string][]string{}
	available := map[string]bool{}
	for _, n := range s.nodes {
		available[n.Name] = n.Available
	}
	for _, g := range s.groups {
		members[g.Name] = g.Members
	}
	seen := map[string]bool{}
	total, ok := 0, false
	stack := []string{name}
	for len(stack) > 0 {
		k := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[k] {
			continue
		}
		seen[k] = true
		if up, has := available[k]; has {
			total++
			ok = ok || up
		} else {
			stack = append(stack, members[k]...)
		}
	}
	return total, ok
}
func catalogValue(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func (c *SourceCatalog) refView(p *CatalogRef) any {
	if p == nil {
		return nil
	}
	var title any
	if s := c.find(p.Source); s != nil {
		title = s.name
	}
	return catalogRow{"source": p.Source, "name": p.Name, "sourceName": title}
}
func (s *catalogSource) preview() catalogRow {
	groups := slices.Clone(s.groups)
	for i := range groups {
		groups[i].Members = slices.Clone(groups[i].Members)
	}
	return catalogRow{"nodes": slices.Clone(s.nodes), "groups": groups, "dropped": []any{}, "notes": []any{}, "ignored": []any{}}
}
func (c *SourceCatalog) sourceView(s *catalogSource, now int64, used []string) catalogRow {
	v := s.preview()
	withdrawn := []string{}
	if s.withdrawn != "" {
		withdrawn = append(withdrawn, s.withdrawn)
	}
	maps.Copy(v, catalogRow{"id": s.id, "kind": s.kind, "name": s.name, "createdAt": s.created, "updatedAt": s.updated, "usedBy": used, "withdrawn": withdrawn})
	switch s.kind {
	case "subscription":
		v["subscription"] = catalogRow{"interval": s.interval, "via": c.refView(s.via), "lastTry": s.lastTry, "lastOk": s.lastOK, "lastError": catalogValue(s.lastError), "info": maps.Clone(s.info), "expired": s.expired(now), "revoked": s.revoked}
	case "file":
		v["file"] = catalogRow{"importedAt": s.imported}
	}
	return v
}
func (c *SourceCatalog) references(source string, records []Record) (used, affected, targets []string) {
	used, affected, targets = []string{}, []string{}, []string{}
	primary := c.primary != nil && c.primary.Source == source
	if primary {
		used = append(used, "default")
		targets = append(targets, c.primary.Name)
	}
	for _, r := range records {
		ref := c.refs[r.ID]
		if ref.Mode == "follow" && primary {
			affected = append(affected, r.ID)
		}
		if ref.Pick != nil && ref.Pick.Source == source {
			used = append(used, r.ID)
			affected = append(affected, r.ID)
			targets = append(targets, ref.Pick.Name)
		}
	}
	for _, s := range c.sources {
		if s.via != nil && s.via.Source == source {
			used = append(used, s.id)
			targets = append(targets, s.via.Name)
		}
	}
	slices.Sort(targets)
	return used, affected, slices.Compact(targets)
}
func (c *SourceCatalog) list(now int64, records []Record) catalogRow {
	views, sources := []catalogRow{}, []catalogRow{}
	other := []string{}
	revisions := map[string]uint64{}
	for _, r := range records {
		p := c.reference(r.ID, now)
		if p.Mode == "" {
			other = append(other, r.ID)
			continue
		}
		views = append(views, catalogRow{"id": r.ID, "state": r.State, "mode": p.Mode, "pick": c.refView(p.Pick), "effective": c.refView(p.Effective), "reason": catalogValue(p.Reason)})
	}
	for _, s := range c.sources {
		used, _, _ := c.references(s.id, records)
		sources = append(sources, c.sourceView(s, now, used))
		revisions[s.id] = s.generation
	}
	component := catalogRow{"installed": false, "version": nil}
	primary := c.refView(c.primary)
	return catalogRow{"default": primary, "defaultWasSet": c.wasSet || primary != nil, "sources": sources, "workspaces": views, "notManaged": other, "component": component, "installCheck": catalogDigest([]any{component, revisions, primary, views, other})}
}
func catalogDiff(before, after *catalogSource) map[string][]string {
	index := func(s *catalogSource) map[string]string {
		m := map[string]string{}
		for _, n := range s.nodes {
			m[n.Name] = catalogDigest(n)
		}
		for _, g := range s.groups {
			m[g.Name] = catalogDigest(g)
		}
		return m
	}
	a, b := index(before), index(after)
	d := map[string][]string{"added": {}, "removed": {}, "changed": {}}
	for k := range a {
		if b[k] == "" {
			d["removed"] = append(d["removed"], k)
		} else if a[k] != b[k] {
			d["changed"] = append(d["changed"], k)
		}
	}
	for k := range b {
		if a[k] == "" {
			d["added"] = append(d["added"], k)
		}
	}
	for _, v := range d {
		slices.Sort(v)
	}
	return d
}
func (c *SourceCatalog) results(ids []string, now int64) []catalogRow {
	rows := []catalogRow{}
	for _, id := range ids {
		r := c.reference(id, now)
		state := "selected"
		if r.Effective == nil {
			state = "blocked"
		}
		rows = append(rows, catalogRow{"id": id, "result": state, "effective": c.refView(r.Effective), "reason": catalogValue(r.Reason)})
	}
	return rows
}
func (q catalogRequest) confirm(preview catalogRow, scope any) error {
	digest := catalogDigest([]any{preview, scope})
	if q.check != "" && q.check != digest {
		return ErrState
	}
	preview["check"] = digest
	return nil
}

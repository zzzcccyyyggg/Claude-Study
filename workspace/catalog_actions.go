package workspace

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

var catalogFailures = map[string]string{
	"address": "地址不可用", "via": "更新引用不可用", "start": "模拟启动失败", "invalid-config": "未通过检查", "too-many": "组超过 512 个节点", "connect": "连接失败", "tls": "证书错误", "timeout": "超时", "http": "请求失败", "revoked": "授权已撤销", "redirect": "重定向次数过多", "size": "超出大小限制", "expanded": "成员过多", "instance-size": "超过容量", "empty": "内容为空", "format": "格式错误", "no-nodes": "没有可用节点", "yaml": "不支持的格式",
}

// Apply consumes synthetic metadata only. Time is in Unix seconds. Records
// supply the workspace inventory; references are set separately by its owner.
func (c *SourceCatalog) Apply(action string, raw []byte, now int64, records []Record) (any, error) {
	if action == "ready" || action == "verify" {
		return c.observe(action, raw, now, records)
	}
	decode := action
	if action == "reconcile" {
		decode = "refresh"
		if len(raw) == 0 {
			raw = []byte("{}")
		}
	}
	q, err := catalogDecode(decode, raw)
	if err != nil || now < 0 {
		return nil, ErrInvalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rows := slices.DeleteFunc(slices.Clone(records), func(r Record) bool { return r.State == "destroyed" })
	slices.SortFunc(rows, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	for i, r := range rows {
		if !commandID(r.ID) || i > 0 && r.ID == rows[i-1].ID {
			return nil, ErrInvalid
		}
	}
	switch action {
	case "reconcile":
		return c.reconcile(q, now, rows)
	case "list":
		return c.list(now, rows), nil
	case "default":
		return c.setDefault(q, now, rows)
	case "test":
		p := &CatalogRef{q.source, q.name}
		if err := c.checkRef(p, now); err != nil {
			return nil, err
		}
		_, up := c.find(q.source).count(q.name)
		if q.failure != "" {
			return catalogRow{"ok": false, "error": q.failure}, nil
		}
		if !up || q.delay < 0 || q.delay > 12000 {
			return catalogRow{"ok": false, "error": "connect"}, nil
		}
		return catalogRow{"ok": true, "delay": q.delay, "now": []string{q.name}}, nil
	case "add", "update", "refresh", "remove":
		if action != "add" && q.id == "" {
			return nil, ErrInvalid
		}
		return c.change(action, q, now, rows)
	}
	return nil, ErrInvalid
}
func (c *SourceCatalog) setDefault(q catalogRequest, now int64, rows []Record) (any, error) {
	var p *CatalogRef
	var scope any
	if q.has["clear"] {
		if !q.clear || q.has["name"] || q.has["source"] {
			return nil, ErrInvalid
		}
	} else {
		p = &CatalogRef{q.source, q.name}
		if e := c.checkRef(p, now); e != nil {
			return nil, e
		}
		scope = c.find(p.Source).generation
	}
	followers, pinned := []catalogRow{}, []catalogRow{}
	ids, blocked, other := []string{}, []string{}, []string{}
	for _, r := range rows {
		ref := c.refs[r.ID]
		switch ref.Mode {
		case "follow":
			followers = append(followers, catalogRow{"id": r.ID, "state": r.State, "running": r.State == "running"})
			ids = append(ids, r.ID)
		case "pinned":
			pinned = append(pinned, catalogRow{"id": r.ID, "pick": c.refView(ref.Pick)})
		case "blocked":
			blocked = append(blocked, r.ID)
		default:
			other = append(other, r.ID)
		}
	}
	out := catalogRow{"old": c.refView(c.primary), "new": c.refView(p), "followers": followers, "pinned": pinned, "blocked": blocked, "notManaged": other}
	if e := q.confirm(out, scope); e != nil {
		return nil, e
	}
	if q.dry {
		return out, nil
	}
	for _, s := range c.sources {
		s.withdrawn = ""
	}
	c.wasSet = c.wasSet || c.primary != nil || p != nil
	c.primary = p
	c.revision++
	out["results"] = c.results(ids, now)
	return out, nil
}

func (c *SourceCatalog) change(action string, q catalogRequest, now int64, rows []Record) (any, error) {
	var s catalogSource
	old := c.find(q.id)
	add, refresh := action == "add", action == "refresh"
	if add {
		if q.name == "" || !slices.Contains([]string{"manual", "file", "subscription"}, q.kind) {
			return nil, ErrInvalid
		}
		s = catalogSource{id: "s" + strconv.Itoa(c.seq+1), name: q.name, kind: q.kind, created: now, interval: 24}
	} else {
		if old == nil || refresh && old.kind != "subscription" {
			return nil, ErrNotFound
		}
		s = *old
		if q.name != "" {
			s.name = q.name
		}
	}
	used, affected, targets := c.references(s.id, rows)
	if action == "remove" {
		out := catalogRow{"removed": false, "refs": used, "affected": affected}
		if e := q.confirm(out, []any{s.id, s.generation, s.name}); e != nil {
			return nil, e
		}
		if q.dry || len(used) > 0 && !q.block {
			return out, nil
		}
		c.rewrite(&s, "", nil, true)
		c.sources = slices.Delete(c.sources, slices.Index(c.sources, old), slices.Index(c.sources, old)+1)
		c.revision++
		return catalogRow{"removed": true, "refs": used, "affected": affected, "results": c.results(affected, now)}, nil
	}
	for _, other := range c.sources {
		if other.id != s.id && other.name == s.name {
			return nil, ErrState
		}
	}
	if s.kind != "subscription" && (q.has["via"] || q.has["interval"] || q.has["info"]) || s.kind != "manual" && (q.has["version"] || q.has["available"]) {
		return nil, ErrInvalid
	}
	if s.kind == "manual" {
		if q.has["nodes"] {
			return nil, ErrInvalid
		}
		if !add {
			if !q.has["version"] {
				q.version = s.nodes[0].Version
			}
			if !q.has["available"] {
				q.available = s.nodes[0].Available
			}
		}
		q.nodes = []catalogNode{{s.name, q.version, q.available}}
		q.groups = []catalogGroup{}
	}
	if q.has["via"] {
		if q.via != nil {
			if q.via.Source == s.id {
				return nil, ErrInvalid
			}
			if e := c.checkRef(q.via, now); e != nil {
				return nil, e
			}
		}
		s.via = q.via
		s.viaWithdrawn = false
		if s.lastError == "via" {
			s.lastError = ""
		}
	}
	if q.has["interval"] {
		s.interval = q.interval
	}
	if s.kind == "subscription" && s.via != nil && (s.viaWithdrawn || c.checkRef(s.via, now) != nil) {
		if refresh {
			q.failure = "via"
		} else if q.nodes != nil {
			return nil, ErrState
		}
	}
	if refresh && q.failure != "" {
		return c.failedRefresh(old, q.failure, now, affected), nil
	}
	if (add || refresh || q.has["info"]) && q.nodes == nil {
		return nil, ErrInvalid
	}
	if q.nodes != nil {
		s.nodes, s.groups = q.nodes, q.groups
		if s.kind == "file" {
			s.imported = now
		}
		if s.kind == "subscription" {
			if refresh {
				if exp := s.info["expire"]; exp > 0 && (s.expired(now) || q.info["expire"] == 0) {
					if q.info == nil {
						q.info = map[string]int64{}
					}
					q.info["expire"] = exp
				}
			} else {
				s.revoked = false
			}
			s.info = q.info
			s.lastTry = now
			s.lastOK = now
			s.lastError = ""
		}
	}

	if !refresh {
		s.updated = now
	}
	var preview any
	if q.nodes != nil {
		preview = s.preview()
	}
	if add {
		out := catalogRow{"preview": preview}
		if e := q.confirm(out, []any{s.kind, s.name, s.via, s.interval}); e != nil {
			return nil, e
		}
		if q.dry {
			return out, nil
		}
		if len(c.sources) >= 32 || c.seq >= 999999 {
			return nil, ErrState
		}
		if !c.room(&s) {
			return nil, ErrState
		}
		c.seq++
		c.revision++
		s.generation = c.revision
		c.sources = append(c.sources, &s)
		return catalogRow{"source": c.sourceView(&s, now, []string{}), "preview": preview}, nil
	}
	diff := catalogDiff(old, &s)
	changed := len(diff["added"])+len(diff["removed"])+len(diff["changed"]) > 0
	if changed {
		for _, name := range targets {
			if n, _ := s.count(name); n > 512 {
				if refresh {
					return c.failedRefresh(old, "too-many", now, affected), nil
				}
				return nil, ErrState
			}
		}
	}
	out := catalogRow{"affected": affected, "diff": diff, "preview": preview}
	scope := []any{s.id, old.generation, s.name, targets, s.via, s.interval}
	if refresh {
		out["id"], out["ok"] = s.id, true
		scope = []any{old.generation, targets, s.info["expire"]}
	}
	if e := q.confirm(out, scope); e != nil {
		return nil, e
	}
	if q.dry {
		return out, nil
	}
	if !c.room(&s) {
		return nil, ErrState
	}
	rename := ""
	if s.kind == "manual" && s.name != old.name {
		rename = old.name
	}
	doApply := !refresh || changed || s.expired(now) || old.expired(now)
	c.rewrite(&s, rename, diff["removed"], false)
	c.revision++
	if changed {
		s.generation = c.revision
	}
	*old = s
	delete(out, "check")
	delete(out, "preview")
	out["results"] = []catalogRow{}
	if doApply {
		out["results"] = c.results(affected, now)
	}
	if !refresh {
		current, _, _ := c.references(s.id, rows)
		out["source"] = c.sourceView(&s, now, current)
	}
	return out, nil
}
func (c *SourceCatalog) room(s *catalogSource) bool {
	size := func(p *catalogSource) int { v, _ := json.Marshal(p.preview()); return len(v) }
	n := size(s)
	if n > 1536<<10 {
		return false
	}
	for _, other := range c.sources {
		if other.id != s.id {
			n += size(other)
		}
	}
	return n <= 12<<20
}
func (c *SourceCatalog) failedRefresh(s *catalogSource, cause string, now int64, ids []string) any {
	s.lastTry, s.lastError = now, cause
	if cause == "revoked" {
		s.revoked = true
	}
	if !s.revoked && !s.expired(now) {
		ids = []string{}
	}
	c.revision++
	return catalogRow{"id": s.id, "ok": false, "error": cause, "message": catalogFailures[cause], "affected": ids, "results": c.results(ids, now)}
}

// A disappearing name must not silently reactivate a prior authorization.
func (c *SourceCatalog) rewrite(s *catalogSource, rename string, removed []string, all bool) {
	update := func(p *CatalogRef) bool {
		if p == nil || p.Source != s.id {
			return false
		}
		if p.Name == rename {
			p.Name = s.name
			return false
		}
		return all || slices.Contains(removed, p.Name)
	}
	if update(c.primary) {
		if all {
			c.wasSet = true
			c.primary = nil
		} else {
			s.withdrawn = c.primary.Name
		}
	}
	for _, other := range c.sources {
		if update(other.via) {
			other.viaWithdrawn = true
			other.lastError = "via"
		}
	}
	for id, r := range c.refs {
		if update(r.Pick) {
			c.refs[id] = CatalogReference{Mode: "blocked"}
		}
	}
}

func (c *SourceCatalog) observe(action string, raw []byte, now int64, rows []Record) (any, error) {
	var id string
	var observed bool
	key := "verified"
	if action == "ready" {
		key = "ready"
	}
	if _, e := requestFields(raw, map[string]any{"id": &id, key: &observed}); e != nil || !commandID(id) || now < 0 {
		return nil, ErrInvalid
	}
	if !slices.ContainsFunc(rows, func(r Record) bool { return r.ID == id && r.State != "destroyed" && r.State != "destroying" }) {
		return nil, ErrNotFound
	}
	if !observed || c.Reference(id, now).Effective == nil {
		return nil, ErrState
	}
	if action == "verify" {
		key = "valid"
	}
	return catalogRow{"id": id, key: true}, nil
}
func (c *SourceCatalog) reconcile(q catalogRequest, now int64, rows []Record) (any, error) {
	if q.has["check"] || q.has["dryRun"] {
		return nil, ErrInvalid
	}
	var due *catalogSource
	for _, s := range c.sources {
		if s.kind == "subscription" && s.interval > 0 && now-s.lastTry >= int64(s.interval)*3600 && (due == nil || s.lastTry < due.lastTry) {
			due = s
		}
	}
	out := catalogRow{"reapplied": []string{}, "refreshed": nil, "due": nil}
	if due != nil {
		out["due"] = due.id
	}
	if len(q.has) == 0 {
		return out, nil
	}
	if due == nil || q.id != due.id {
		return nil, ErrState
	}
	a, e := c.change("refresh", q, now, rows)
	if e != nil {
		return nil, e
	}
	result := a.(catalogRow)
	out["refreshed"] = catalogRow{"id": q.id, "ok": result["ok"]}
	ids := []string{}
	for _, v := range result["results"].([]catalogRow) {
		ids = append(ids, v["id"].(string))
	}
	out["reapplied"] = ids
	return out, nil
}

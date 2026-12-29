package workspace

func (e *EgressState) Apply(action, id string, raw []byte, now int64, m *Manager, c *SourceCatalog) (any, error) {
	return e.ApplyObserved(action, id, raw, now, m, c, EgressFixture{})
}

// ApplyObserved updates only synthetic records. A pre-commit failure
// preserves the previous choice. A failure after binding leaves the new
// choice available for inspection and a subsequent retry.
func (e *EgressState) ApplyObserved(action, id string, raw []byte, now int64, m *Manager, c *SourceCatalog, f EgressFixture) (any, error) {
	if m == nil || c == nil || now < 0 {
		return nil, ErrInvalid
	}
	switch f.Fault {
	case "", "missing", "changed", "source-changed", "conflict", "write", "apply", "guard", "test":
	default:
		return nil, ErrInvalid
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return nil, &SetupError{7, "状态", "编号不存在"}
	}
	p := e.profiles[id]
	managed := p.generation == u.generation && !u.retired()
	if !managed {
		p = egressProfile{generation: u.generation}
	}
	allowed := u.State == "stopped" || u.State == "failed"
	wrongState := &SetupError{3, "状态", "运行中要先停止，再改代理出口"}
	changed := &SetupError{3, egressStep, "出口已变化，请重新读取"}
	conflict := &SetupError{6, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖"}
	switch action {
	case "test-egress", "observe":
		if !managed {
			return nil, &SetupError{3, egressStep, "这一套没有配置代理出口"}
		}
		_, stamp := egressReference(c, id, now)
		if stamp != p.stamp {
			// A new source generation cannot inherit the previous sample.
			// Only an explicit observation below can supply a fresh one.
			p.changed = now
			p.observed.statusText = ""
		}
		o, frames, err := parseEgressObservation(raw, p.observed, action == "test-egress")
		if err != nil {
			return nil, err
		}
		if action == "test-egress" {
			if o.running() && f.Fault == "test" {
				return nil, egressFailure()
			}
			return egressTest(id, o, frames, p.changed, now), nil
		}
		p.stamp, p.observed = stamp, o
		e.save(id, p)
		return e.status(u, c, now), nil
	case "clear-egress":
		if !allowed {
			return nil, wrongState
		}
		var direct bool
		if len(raw) > 0 {
			_, err := requestFields(raw, map[string]any{"direct": &direct})
			if len(raw) > 64 || err != nil {
				if !managed && !u.EgressPending {
					return nil, badEgress()
				}
				direct = false
			}
		}
		if (managed || u.EgressPending) && !direct {
			return nil, &SetupError{3, egressStep, "这一套由 Mihomo 管着：清除后会直连公网，要明确确认（不想上网请改成停用）"}
		}
		if f.Fault == "changed" {
			return nil, changed
		}
		if f.Fault == "conflict" {
			return nil, conflict
		}
		if f.Fault == "write" {
			return nil, egressFailure()
		}
		if err := c.SetReference(id, "", nil, now); err != nil {
			return nil, err
		}
		e.forget(id)
		if u.EgressPending {
			u.EgressPending = false
			e.revision++
		}
		return EgressResult{ID: id}, nil
	case "set-egress":
		spec, err := parseEgress(raw)
		if err != nil {
			return nil, err
		}
		if !allowed && !(managed && spec.Mode == "blocked" && u.State == "running") {
			return nil, wrongState
		}
		if !managed && f.Fault == "missing" {
			return nil, &SetupError{3, "Mihomo 出口", "这台服务器没装 Mihomo"}
		}
		if f.Fault == "changed" {
			return nil, changed
		}
		if spec.Pick != nil {
			if err := c.CheckRef(spec.Pick, now); err != nil {
				return nil, egressRefError(err)
			}
			if f.Fault == "source-changed" {
				return nil, &SetupError{3, egressStep, "出口来源已变化，请重新选择"}
			}
		}
		if f.Fault == "conflict" {
			return nil, conflict
		}
		if f.Fault == "write" {
			return nil, egressFailure()
		}
		if err := c.SetReference(id, spec.Mode, spec.Pick, now); err != nil {
			return nil, egressRefError(err)
		}
		r, stamp := egressReference(c, id, now)
		result := "unchanged"
		if !managed || p.stamp != stamp || p.failed {
			result = "pending"
			if u.State == "running" {
				result = "applied"
			}
			p.stamp, p.changed = stamp, now
			p.observed.statusText = ""
		}
		if u.EgressPending {
			u.EgressPending = false
			e.revision++
		}
		p.failed = f.Fault == "apply"
		if f.Fault == "guard" {
			v := false
			p.observed.guard = &v
		} else if p.observed.guard != nil && !*p.observed.guard {
			p.observed.guard = nil
		}
		e.save(id, p)
		if p.failed || f.Fault == "guard" {
			return nil, egressFailure()
		}
		return EgressResult{ID: id, Egress: egressSummary(r), Result: &EgressChange{id, result, r.Effective, egressReason(r.Reason)}}, nil
	default:
		return nil, ErrInvalid
	}
}

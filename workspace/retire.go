package workspace

import "slices"

// A non-nil empty leftovers list distinguishes a completed inspection
// from the no-op response to keeping an already retained home.
type RetireResult struct {
	ID              string   `json:"id"`
	State           string   `json:"state"`
	HomeKept        bool     `json:"homeKept"`
	Deleted         bool     `json:"deleted,omitempty"`
	Leftovers       []string `json:"leftovers,omitzero"`
	Changed         bool     `json:"-"`
	ChannelsRetired bool     `json:"-"`
}

type retireObservation struct {
	owner, failStep string
	unitsMissing    bool
	leftovers       []string
}

func parseRetire(raw []byte) (retireObservation, error) {
	var q retireObservation
	if len(raw) == 0 {
		return q, nil
	}
	if len(raw) > 2048 {
		return q, badLifecycleInput()
	}
	_, err := requestFields(raw, map[string]any{"failStep": &q.failStep, "owner": &q.owner, "unitsMissing": &q.unitsMissing, "leftovers": &q.leftovers})
	if err != nil {
		return q, badLifecycleInput()
	}
	switch q.owner {
	case "", "owned", "missing", "foreign", "remaining":
	default:
		return q, badLifecycleInput()
	}
	switch q.failStep {
	case "", "停止转发", "停止服务", "停止网络", "删除网络", "停用单元", "单元文件冲突", "删除单元文件", "重载 systemd", "删除用户", "内部错误":
	default:
		return q, badLifecycleInput()
	}
	for i, v := range q.leftovers {
		switch v {
		case "unit", "scripts", "egress", "rules", "proxy", "locale", "shell", "desktop", "bridge", "namespace", "files", "owner", "home", "compute":
		default:
			return q, badLifecycleInput()
		}
		if slices.Contains(q.leftovers[:i], v) {
			return q, badLifecycleInput()
		}
	}
	return q, nil
}

// Caller holds the manager lock. Revoke only the retiring communication
// area or active associations pointing at this particular work allocation.
func (m *Manager) retireAssociations(u *unit) {
	for _, c := range m.records {
		if c.Role != Comm {
			continue
		}
		if c != u && (c.Target != u.ID || c.targetGeneration != u.generation) {
			continue
		}
		*c.Xfer = Xfer{}
		c.fileRegistered = false
	}
	m.retireForwarders(u.ID, "", nil)
	u.stations = stationSet{}
}

// A named failure denotes the first failure at that stage. Only the
// logical consequences are modeled. No host object is inspected.
func (q retireObservation) retireResources(u *unit) *SetupError {
	switch q.failStep {
	case "停止转发", "停止服务":
		return lifecycleFailure(q.failStep)
	}
	u.serviceLive = false
	switch q.failStep {
	case "停止网络", "删除网络", "单元文件冲突", "删除单元文件":
		return lifecycleFailure(q.failStep)
	case "停用单元":
		if !q.unitsMissing {
			return lifecycleFailure(q.failStep)
		}
	}
	u.operatorGrants = nil
	if q.failStep == "重载 systemd" {
		return lifecycleFailure(q.failStep)
	}
	return nil
}
func (q retireObservation) deleteHome(u *unit) *SetupError {
	if q.owner == "foreign" && u.User != u.ID {
		return &SetupError{6, "删除用户", "这个用户不是本系统建的，不删"}
	}
	if q.owner == "remaining" || q.failStep == "删除用户" {
		return lifecycleFailure("删除用户")
	}
	return nil
}

// DestroyObserved keeps changes completed before an error. Repeating a
// keep request is idempotent. Deleting a retained home skips prior stages.
func (m *Manager) DestroyObserved(id string, keepHome bool, raw []byte) (RetireResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return RetireResult{}, setupUnknown()
	}
	out := RetireResult{ID: id, State: u.State, HomeKept: u.HomeKept}
	q, err := parseRetire(raw)
	if err != nil {
		return out, err
	}
	retained := u.State == "destroyed" && u.HomeKept
	if retained && keepHome {
		return out, nil
	}
	if !LegalTransition(u.State, "destroying") {
		return out, &SetupError{3, "状态", "当前状态不能拆除"}
	}
	u.move("destroying")
	out.Changed = true
	fail := func(fault *SetupError) (RetireResult, error) {
		u.failLifecycle(fault)
		out.State = u.State
		return out, fault
	}
	if !retained {
		m.retireAssociations(u)
		out.ChannelsRetired = true
		if fault := q.retireResources(u); fault != nil {
			return fail(fault)
		}
	}
	if q.failStep == "内部错误" {
		return fail(lifecycleFailure(q.failStep))
	}
	if !keepHome {
		if fault := q.deleteHome(u); fault != nil {
			return fail(fault)
		}
		delete(m.records, id)
		out.Deleted = true
	} else {
		u.EgressPending = false
		u.locale = localeState{}
		u.HomeKept = true
		u.move("destroyed")
	}
	out.State = "destroyed"
	out.HomeKept = keepHome
	out.Leftovers = []string{}
	for _, item := range q.leftovers {
		if !keepHome || item != "owner" && item != "home" {
			out.Leftovers = append(out.Leftovers, item)
		}
	}
	return out, nil
}

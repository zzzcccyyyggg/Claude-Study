package workspace

import (
	"encoding/json"
	"maps"
	"slices"
	"unicode/utf8"
)

type PortMove struct {
	ID   string `json:"id"`
	From int    `json:"from"`
	To   int    `json:"to"`
}

type PortMigration struct {
	Group   int        `json:"group"`
	Moved   []PortMove `json:"moved"`
	Changed bool       `json:"-"`
}

type PortLinkUpdate struct {
	Touched    []string     `json:"touched"`
	Reconciled FWLinkReport `json:"reconciled"`
}

type PortChange struct {
	LinkUpdate *PortLinkUpdate `json:"linkUpdate,omitempty"`
	ID         string          `json:"id"`
	State      string          `json:"state"`
	Port       int             `json:"port"`
	Changed    bool            `json:"-"`
}

func (m *Manager) PortGroup() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.limits.PortGroup
}

func badGroup() error { return &SetupError{3, "端口组", "端口组配置无效"} }

// ReadPortGroup consumes an in-memory configuration document. A nil
// document represents a missing file. Other manager settings are opaque.
func ReadPortGroup(raw []byte) (int, error) {
	if raw == nil {
		return 0, nil
	}
	var doc map[string]json.RawMessage
	if !utf8.Valid(raw) || json.Unmarshal(raw, &doc) != nil {
		return 0, badGroup()
	}
	return portGroupValue(doc)
}

func portGroupValue(doc map[string]json.RawMessage) (int, error) {
	if doc == nil {
		return 0, badGroup()
	}
	if b, ok := doc["portGroup"]; ok {
		var g *int
		if json.Unmarshal(b, &g) != nil || g == nil || *g < 0 || *g > 3 {
			return 0, badGroup()
		}
		return *g, nil
	}
	return 0, nil
}

func portIndex(port int) int {
	for g := 0; g < 4; g++ {
		if n := port - (6768 + g*1000); n >= 0 && n < 8 {
			return n
		}
	}
	return -1
}

// Observations are per call. Only the configured group and reservation
// list persist. No value is interpreted as a path or executable argument.
type portFixture struct {
	group              int
	reserved, occupied []int
	listenersAfter     []int
	failID, failStep   string
	forwarderFault     string
	observeLinks       bool
}

func (m *Manager) portFixture(raw []byte, migrate bool) (portFixture, error) {
	q := portFixture{group: m.limits.PortGroup, reserved: slices.Clone(m.limits.ReservedPorts)}
	if len(raw) > 8192 {
		return q, ErrInvalid
	}
	if len(raw) > 0 {
		fields := map[string]any{"occupiedPorts": &q.occupied, "listenersAfter": &q.listenersAfter, "failStep": &q.failStep}
		if migrate {
			if _, e := ReadPortGroup(raw); e != nil {
				return q, e
			}
			fields["portGroup"] = &q.group
			fields["reservedPorts"] = &q.reserved
			fields["failID"] = &q.failID
		}
		if !migrate {
			fields["forwarderFault"] = &q.forwarderFault
			fields["observeLinks"] = &q.observeLinks
		}
		seen, e := requestFields(raw, fields)
		if e != nil || seen["forwarderFault"] && !oneOfCommandWords(q.forwarderFault, "write", "conflict", "reload", "restart") || (q.forwarderFault != "" && q.failStep != "") {
			return q, ErrInvalid
		}
	}
	if q.group < 0 || q.group > 3 {
		return q, badGroup()
	}
	if q.failID != "" && (!commandID(q.failID) || q.failStep == "") {
		return q, ErrInvalid
	}
	switch q.failStep {
	case "", "停止转发", "停止服务", "生成单元", "单元文件冲突", "重载 systemd", "工作区服务", "环境变量", "转发", "端口":
	default:
		return q, ErrInvalid
	}
	for _, ports := range [][]int{q.occupied, q.listenersAfter} {
		for _, p := range ports {
			if p < 1 || p > 65535 {
				return q, ErrInvalid
			}
		}
	}
	base := 6768 + q.group*1000
	for _, p := range q.reserved {
		if p < base || p >= base+8 {
			return q, &SetupError{3, "整机准备", "保留端口配置无效"}
		}
	}
	return q, nil
}

func (m *Manager) rejectPort(id string, port int, q portFixture) error {
	if slices.Contains(q.reserved, port) {
		return &SetupError{3, "端口", "端口已被保留"}
	}
	if !m.portFree(port, id) || slices.Contains(q.occupied, port) {
		return &SetupError{3, "端口", "端口已被占用"}
	}
	return nil
}

func (m *Manager) pickPort(u *unit, q portFixture) (int, error) {
	index := portIndex(u.Port)
	if index < 0 {
		return 0, &SetupError{6, "端口组", "记录里的端口不属于任何端口组"}
	}
	base := 6768 + 1000*q.group
	if m.rejectPort(u.ID, base+index, q) == nil {
		return base + index, nil
	}
	for port := base; port < base+8; port++ {
		if port != base+index && m.rejectPort(u.ID, port, q) == nil {
			return port, nil
		}
	}
	return 0, &SetupError{4, "端口", "新的端口组里没有空闲端口"}
}

func portMovable(state string) bool {
	return state == "running" || state == "stopped" || state == "failed"
}

// MigratePortGroup applies the simulated host configuration first, then
// checks ALL pending states before moving the first record. An operation
// error does not undo the new configuration or earlier completed moves.
func (m *Manager) MigratePortGroup(raw []byte) (PortMigration, error) {
	return m.migratePortGroup(raw, false)
}

// MigratePortGroupV38 retains the old feature-only limits projection.
func (m *Manager) MigratePortGroupV38(raw []byte) (PortMigration, error) {
	return m.migratePortGroup(raw, true)
}

func (m *Manager) migratePortGroup(raw []byte, legacy bool) (PortMigration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := PortMigration{Group: m.limits.PortGroup, Moved: []PortMove{}}
	q, e := m.portFixture(raw, true)
	if e != nil {
		return result, e
	}
	result.Changed = q.group != m.limits.PortGroup || !slices.Equal(q.reserved, m.limits.ReservedPorts)
	result.Group = q.group
	m.limits.PortGroup, m.limits.ReservedPorts = q.group, q.reserved
	if r := &m.profile.resources; !legacy && (r.portsSet || len(q.reserved) > 0) {
		r.first, r.mask, r.portsSet = 0, 0, true
		for _, port := range q.reserved {
			r.addPort(port) // portFixture checked every port against the new group.
		}
	}
	base := 6768 + q.group*1000
	var pending []*unit
	for _, id := range slices.Sorted(maps.Keys(m.records)) {
		u := m.records[id]
		if u.State == "destroyed" || u.Port >= base && u.Port < base+8 {
			continue
		}
		if !portMovable(u.State) {
			return result, &SetupError{3, "状态", "有工作区正在创建、启动、停止或拆除，等它做完再试"}
		}
		pending = append(pending, u)
	}
	for _, u := range pending {
		old := u.Port
		next, e := m.pickPort(u, q)
		if e != nil {
			return result, e
		}
		change, e := m.changePort(u.ID, next, q)
		result.Changed = result.Changed || change.Changed
		if e != nil {
			return result, e
		}
		result.Moved = append(result.Moved, PortMove{u.ID, old, next})
	}
	return result, nil
}

// SetPortObserved also permits a failed record to retry its current port.
func (m *Manager) SetPortObserved(id string, port int, raw []byte) (PortChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q, e := m.portFixture(raw, false)
	if e != nil {
		return PortChange{}, e
	}
	return m.changePort(id, port, q)
}

func (m *Manager) changePort(id string, port int, q portFixture) (PortChange, error) {
	u := m.records[id]
	if u == nil {
		return PortChange{}, &SetupError{7, "状态", "编号不存在"}
	}
	if !portMovable(u.State) {
		return PortChange{}, &SetupError{3, "状态", "当前状态不能更换端口"}
	}
	base := 6768 + q.group*1000
	if port < base || port >= base+8 {
		return PortChange{}, &SetupError{3, "端口", "端口不在这台服务器的端口组里"}
	}
	if u.Port == port && u.State != "failed" {
		return PortChange{}, &SetupError{3, "端口", "端口没有变化"}
	}
	if e := m.rejectPort(id, port, q); e != nil {
		return PortChange{}, e
	}
	if q.forwarderFault != "" && u.Role != Work {
		return PortChange{}, ErrInvalid
	}
	prior := m.wantedLinkRules()
	running := u.State == "running"
	old := u.Port
	if running {
		u.move("starting")
	} else {
		u.move("stopping")
	}
	u.Port = port
	steps := []string{"停止转发", "停止服务", "单元文件冲突", "生成单元", "重载 systemd"}
	if running {
		steps = append(steps, "工作区服务", "环境变量", "转发")
	}
	for _, step := range append(steps, "端口") {
		fail := q.failStep == step && (q.failID == "" || q.failID == id)
		if step == "端口" {
			// Only a restarted service may still listen on its new port.
			fail = fail || (!running && slices.Contains(q.listenersAfter, port)) ||
				(old != port && slices.Contains(q.listenersAfter, old))
		}
		if fail {
			u.move("failed")
			u.setup.failedStep, u.setup.failureIndex = step, len(u.history)
			message := "这一步失败"
			if step == "单元文件冲突" {
				message = "已有同名文件不是本系统生成的，不覆盖"
			}
			return PortChange{ID: id, State: u.State, Port: port, Changed: true}, &SetupError{6, step, message}
		}
		switch step {
		case "停止服务":
			u.serviceLive = false
		case "工作区服务":
			u.serviceLive = true
		}
	}
	if running {
		u.move("running")
	} else {
		u.move("stopped")
	}
	touched := m.targetPortChanged(id, q.forwarderFault, nil)
	change := PortChange{ID: id, State: u.State, Port: port, Changed: true}
	if q.observeLinks || len(touched) != 0 {
		report, _ := m.reconcileLinks(LinkReconcileInput{Current: prior})
		if q.observeLinks {
			change.LinkUpdate = &PortLinkUpdate{Touched: touched, Reconciled: report}
		}
	}
	return change, nil
}

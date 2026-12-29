package workspace

import (
	"regexp"
	"slices"
)

var setupAgents = [...]struct {
	id  string
	bit int
}{
	{"codex", 1}, {"claude", 2}, {"grok", 4}, {"antigravity", 16},
}

func agentIndex(id string) int {
	for i, a := range setupAgents {
		if a.id == id {
			return i
		}
	}
	return -1
}

type AgentStatus struct {
	ID        string  `json:"id"`
	State     string  `json:"state"`
	Version   *string `json:"version"`
	CheckedAt int64   `json:"checkedAt,omitempty"`
	Latest    string  `json:"latest,omitempty"`
}

// AgentSnapshot describes a complete synthetic environment, including old
// installation metadata. Omitted agents are absent, not broken.
type AgentSnapshot struct {
	SetupVersion int           `json:"setupVersion"`
	SetupMissing []string      `json:"setupMissing"`
	Agents       []AgentStatus `json:"agents"`
	Unreadable   bool          `json:"unreadable,omitempty"`
}

type AgentResult struct {
	ID           string        `json:"id"`
	Agent        string        `json:"agent,omitempty"`
	Action       string        `json:"action,omitempty"`
	SetupMissing []string      `json:"setupMissing"`
	AgentsBroken []string      `json:"agentsBroken"`
	Agents       []AgentStatus `json:"agents"`
}

type agentState struct {
	state, version, latest string
	checkedAt              int64
}

var agentVersion = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}[0-9A-Za-z.+-]{0,40}$`)

func observedVersion(value string) string {
	if agentVersion.MatchString(value) {
		return value
	}
	return ""
}
func observedCheck(at int64) bool { return at > 0 && at < 1<<40 }

// SetAgentSnapshot replaces the synthetic observations atomically. It
// cannot create or start a workspace, and never resolves any home path.
func (m *Manager) SetAgentSnapshot(id string, q AgentSnapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil || u.retired() {
		return setupUnknown()
	}
	if q.SetupVersion < 0 || q.SetupVersion > 1000 || u.Role == Comm && len(q.Agents) > 0 {
		return ErrInvalid
	}
	next := setupState{version: q.SetupVersion, unreadable: q.Unreadable, failedStep: u.setup.failedStep, failureIndex: u.setup.failureIndex}
	for _, name := range []string{"codex", "claude", "grok", "deepseek", "antigravity"} {
		if slices.Contains(q.SetupMissing, name) {
			next.missing = append(next.missing, name)
		}
	}
	if len(next.missing) != len(q.SetupMissing) {
		return ErrInvalid
	}
	for _, item := range q.Agents {
		i := agentIndex(item.ID)
		if i < 0 || next.agents[i].state != "" || (item.State != "ok" && item.State != "absent" && item.State != "broken") {
			return ErrInvalid
		}
		current := agentState{state: item.State}
		if item.Version != nil && item.State != "absent" && (item.ID != "antigravity" || item.State == "ok") {
			current.version = observedVersion(*item.Version)
		}
		if observedCheck(item.CheckedAt) {
			current.checkedAt = item.CheckedAt
			current.latest = observedVersion(item.Latest)
		}
		next.agents[i] = current
	}
	u.setup = next
	return nil
}

func (u *unit) agentResult() AgentResult {
	out := AgentResult{ID: u.ID, SetupMissing: append([]string{}, u.setup.missing...), Agents: []AgentStatus{}, AgentsBroken: []string{}}
	if u.Role == Comm || u.setup.version < 1 || u.State == "destroyed" || u.setup.unreadable {
		return out
	}
	for i, a := range setupAgents {
		s := u.setup.agents[i]
		row := AgentStatus{ID: a.id, State: s.state, CheckedAt: s.checkedAt, Latest: s.latest}
		if row.State == "" {
			row.State = "absent"
		}
		if s.version != "" {
			row.Version = &s.version
		}
		if row.State == "broken" {
			out.AgentsBroken = append(out.AgentsBroken, a.id)
		}
		out.Agents = append(out.Agents, row)
	}
	return out
}

// Check observations belong to a single refresh. Enforce the same time
// and version limits as the original status reader. Never invent a clock.
func (s *setupState) check(q SetupInput) {
	if q.CheckFailed || !observedCheck(q.CheckedAt) {
		return
	}
	for i, a := range setupAgents {
		s.agents[i].checkedAt = q.CheckedAt
		s.agents[i].latest = observedVersion(q.Latest[a.id])
	}
}

func (s *agentState) install(latest string) {
	if s.state != "ok" {
		s.version = ""
	}
	s.state = "ok"
	if version := observedVersion(latest); version != "" {
		s.version = version
	}
}

func (s *setupState) batch(q SetupInput, missing []string, repair bool) []string {
	failed := []string{}
	for i, a := range setupAgents {
		current := &s.agents[i]
		if slices.Contains(missing, a.id) {
			failed = append(failed, a.id)
			continue
		}
		if repair && current.state != "broken" {
			continue
		}
		// Full setup skips a busy npm and records non-usable entries.
		// The native agent uses a separate installer.
		if q.NPMBusy && a.id != "antigravity" {
			if current.state != "ok" {
				failed = append(failed, a.id)
			}
			continue
		}
		current.install(q.Latest[a.id])
	}
	s.check(q)
	return failed
}

const npmBusyMessage = "这一套里另一个 npm 正在安装（多半是智能体自己在升级），这次没有动它；过几分钟再试"

func (m *Manager) precheckAgent(id, what string, q SetupInput) (*unit, error) {
	u := m.records[id]
	switch {
	case u == nil || u.State == "destroyed":
		return nil, setupUnknown()
	case u.Role == Comm:
		return nil, &SetupError{3, "智能体", "通讯区不装智能体"}
	case u.setup.version < 1:
		return nil, &SetupError{3, "智能体", "这一套还没有安装环境，先安装环境"}
	case u.State != "running" && u.State != "stopped":
		return nil, &SetupError{3, "状态", "当前状态不能" + what}
	}
	if e := setupPlatform(q); e != nil {
		return nil, e
	}
	if q.UnitConflict {
		return nil, &SetupError{6, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖"}
	}
	if u.State == "stopped" {
		if e := setupNetwork(u, q); e != nil {
			return nil, e
		}
	}
	return u, nil
}

func agentAttempt(q SetupInput, what string, npm bool) *SetupError {
	if q.NPMBusy && npm || q.ExitCode == 75 && !q.ResultMissing {
		return &SetupError{5, "智能体", npmBusyMessage}
	}
	if q.StartFailed || q.ResultMissing {
		return &SetupError{6, "智能体", what + "没有成功"}
	}
	return nil
}

func (m *Manager) RepairAgents(id string, q SetupInput) (AgentResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, e := m.precheckAgent(id, "重装智能体", q)
	if e != nil {
		return AgentResult{}, e
	}
	needNPM := false
	for i, a := range setupAgents {
		if a.id != "antigravity" && u.setup.agents[i].state == "broken" {
			needNPM = true
		}
	}
	if e := agentAttempt(q, "重装", needNPM); e != nil {
		return AgentResult{}, e
	}
	missing, ok := SetupMissing(q.ExitCode)
	if !ok {
		return AgentResult{}, &SetupError{6, "智能体", "重装没有成功"}
	}
	u.setup.missing = u.setup.batch(q, missing, true)
	return u.agentResult(), nil
}

func (m *Manager) Agent(id, action, name string, q SetupInput) (AgentResult, error) {
	verb := map[string]string{"check": "检查新版本", "install": "安装", "update": "更新", "uninstall": "卸载"}[action]
	idx := agentIndex(name)
	if verb == "" || action == "check" && name != "all" || action != "check" && idx < 0 {
		return AgentResult{}, &SetupError{2, "参数校验", "参数不合法"}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	operation := verb
	if action != "check" {
		operation += "智能体"
	}
	u, e := m.precheckAgent(id, operation, q)
	if e != nil {
		return AgentResult{}, e
	}
	if e := agentAttempt(q, verb, action != "check" && name != "antigravity"); e != nil {
		return AgentResult{}, e
	}
	if q.ExitCode != 0 || action == "check" && q.CheckFailed {
		return AgentResult{}, &SetupError{6, "智能体", verb + "没有成功"}
	}
	if action != "check" {
		current := &u.setup.agents[idx]
		if action == "uninstall" {
			current.state, current.version = "absent", ""
		} else {
			current.install(q.Latest[name])
		}
		u.setup.missing = slices.DeleteFunc(u.setup.missing, func(v string) bool { return v == name })
	}
	u.setup.check(q)
	out := u.agentResult()
	out.Action, out.Agent = action, name
	return out, nil
}

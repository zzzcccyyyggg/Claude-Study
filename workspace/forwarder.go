package workspace

import (
	"maps"
	"slices"
)

// ForwarderState is an in-memory observation for a single communication
// allocation. Port tracks the installed definition. ActivePort tracks the
// running instance, which may still use the previous definition.
type ForwarderState struct {
	Installed  bool `json:"installed"`
	Enabled    bool `json:"enabled"`
	Running    bool `json:"running"`
	Port       int  `json:"port"`
	ActivePort int  `json:"activePort"`
	PairUnit   bool `json:"pairUnit"`
}

// Ready also checks the running instance. A rewritten definition alone
// does not establish that the target has switched successfully.
func (s ForwarderState) Ready(port int) bool {
	return port > 0 && s.Installed && s.Enabled && s.Running && s.Port == port && s.ActivePort == port
}

func (m *Manager) Forwarder(id string) (ForwarderState, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if c := m.records[id]; c != nil && c.Role == Comm {
		return c.forwarder, true
	}
	return ForwarderState{}, false
}

// OrcaLinkInvolved is a cleanup decision, independent of service readiness
// and pairing status. The link record can outlive its target.
func (m *Manager) OrcaLinkInvolved(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.orcaLinkInvolved(id)
}

func (m *Manager) orcaLinkInvolved(id string) bool {
	if !commandID(id) {
		return false
	}
	for _, c := range m.records {
		if c.Role == Comm && c.Link != nil && c.Link.Enabled && (c.ID == id || c.Target == id) {
			return true
		}
	}
	return false
}

func forwarderStep(trace *[]string, step string) {
	if trace != nil {
		*trace = append(*trace, step)
	}
}

func forwarderFailure() *SetupError {
	return lifecycleFailure("Orca 通道")
}

// write records the requested definition before reloading it. An unchanged
// definition skips both operations. An explicit conflict stands for a foreign
// file, which is never adopted as an installed service.
func (s *ForwarderState) write(port int, fault string, trace *[]string) *SetupError {
	if s.Installed && s.Port == port && fault != "conflict" && fault != "write" {
		return nil
	}
	forwarderStep(trace, "write")
	if fault == "conflict" {
		return lifecycleFailure("单元文件冲突")
	}
	if fault == "write" || port < 1 || port > 65535 {
		return forwarderFailure()
	}
	s.Installed, s.Port = true, port
	forwarderStep(trace, "reload")
	if fault == "reload" {
		return forwarderFailure()
	}
	return nil
}

func (s *ForwarderState) install(port int, fault string, trace *[]string) *SetupError {
	if failure := s.write(port, fault, trace); failure != nil {
		return failure
	}
	forwarderStep(trace, "enable")
	if fault == "enable" {
		return forwarderFailure()
	}
	s.Enabled = true
	return nil
}

func (s *ForwarderState) inactive() {
	s.Running, s.ActivePort = false, 0
}

// The service probe reports process state only. Route authorization must
// additionally check Ready against the currently allocated target port.
func (s *ForwarderState) active(fault string, trace *[]string) bool {
	forwarderStep(trace, "active")
	if fault == "inactive" {
		s.inactive()
	}
	return s.Running
}

func (s *ForwarderState) start(fault string, trace *[]string) bool {
	return s.startUnit(fault, trace) && s.active(fault, trace)
}

func (s *ForwarderState) startUnit(fault string, trace *[]string) bool {
	forwarderStep(trace, "start")
	if fault == "start" || !s.Installed {
		s.inactive()
		return false
	}
	if !s.Running {
		s.Running, s.ActivePort = true, s.Port
	}
	return true
}

func (s *ForwarderState) stop(fault string, trace *[]string) *SetupError {
	forwarderStep(trace, "stop")
	if fault == "stop" {
		return forwarderFailure()
	}
	s.inactive()
	return nil
}

func (s *ForwarderState) drop(fault string, trace *[]string) *SetupError {
	if failure := s.stop(fault, trace); failure != nil {
		return failure
	}
	forwarderStep(trace, "disable")
	if fault == "disable" {
		return forwarderFailure()
	}
	s.Enabled = false
	forwarderStep(trace, "delete")
	// A failed unlink leaves the installed definition and does not prevent
	// a reload. A stop or disable failure above stops the sequence instead.
	if fault != "delete" && fault != "conflict" {
		s.Installed, s.Port = false, 0
	}
	forwarderStep(trace, "reload")
	if fault == "reload" {
		return forwarderFailure()
	}
	return nil
}

// pair models just the one-shot unit. No argument, state or trace entry
// contains a pairing value. The caller checks readiness and owns Link.Paired.
func (s *ForwarderState) pair(fault string, trace *[]string) *SetupError {
	defer func() {
		forwarderStep(trace, "pair-delete")
		if fault != "cleanup" && fault != "conflict" {
			s.PairUnit = false
		}
		forwarderStep(trace, "pair-reload")
	}()
	forwarderStep(trace, "pair-write")
	if fault == "conflict" {
		return lifecycleFailure("单元文件冲突")
	}
	s.PairUnit = true
	forwarderStep(trace, "reload")
	if fault == "reload" {
		return forwarderFailure()
	}
	forwarderStep(trace, "pair-start")
	forwarderStep(trace, "pair-status")
	switch fault {
	case "rejected":
		return &SetupError{6, "Orca 通道", "配对凭据不对"}
	case "noCLI":
		return &SetupError{6, "Orca 通道", "通讯区里还没有 orca 命令行（先启动一次通讯区里的 Orca）"}
	case "failed":
		return &SetupError{6, "Orca 通道", "配对没有成功"}
	}
	return nil
}

// Lifecycle hooks run under the caller's manager lock. The enclosing
// operation handles rule reconciliation separately.
func (m *Manager) ensureForwarder(c *unit, fault string, trace *[]string) *bool {
	return m.ensureForwarderWithReconcile(c, fault, trace, nil)
}

// Reconcile once after the installation/start attempt, even on failure.
// Only probe activity after a successful start and the reconciliation.
func (m *Manager) ensureForwarderWithReconcile(c *unit, fault string, trace *[]string, reconcile func()) *bool {
	if c == nil || c.Role != Comm || c.Link == nil || !c.Link.Enabled {
		return nil
	}
	active := false
	w := m.records[c.Target]
	if w == nil || w.Role != Work || w.State == "destroyed" || w.generation != c.targetGeneration {
		return &active
	}
	started := c.forwarder.install(w.Port, fault, trace) == nil && c.forwarder.startUnit(fault, trace)
	if reconcile != nil {
		reconcile()
	}
	active = started && c.forwarder.active(fault, trace)
	return &active
}

func (m *Manager) stopForwarder(c *unit, fault string, trace *[]string) *SetupError {
	if c == nil || c.Role != Comm || c.Link == nil || !c.Link.Enabled {
		return nil
	}
	return c.forwarder.stop(fault, trace)
}

func (m *Manager) targetPortChanged(targetID, fault string, trace *[]string) []string {
	touched := []string{}
	w := m.records[targetID]
	if w == nil || w.Role != Work || w.State == "destroyed" {
		return touched
	}
	for _, id := range slices.Sorted(maps.Keys(m.records)) {
		c := m.records[id]
		if c.Role != Comm || c.State == "destroyed" || c.Target != targetID || w.generation != c.targetGeneration ||
			c.Link == nil || !c.Link.Enabled {
			continue
		}
		touched = append(touched, id)
		c.Link.Paired = false
		if c.forwarder.write(w.Port, fault, trace) != nil || c.State != "running" {
			continue
		}
		forwarderStep(trace, "restart")
		c.forwarder.inactive()
		if fault != "restart" {
			c.forwarder.Running, c.forwarder.ActivePort = true, w.Port
		}
	}
	return touched
}

func (m *Manager) retireForwarders(id, fault string, trace *[]string) int {
	retiring := m.records[id]
	if retiring == nil {
		return 0
	}
	count := 0
	for _, key := range slices.Sorted(maps.Keys(m.records)) {
		c := m.records[key]
		if c.Role != Comm {
			continue
		}
		if c != retiring && (retiring.Role != Work || c.Target != id ||
			c.targetGeneration != retiring.generation || c.Link == nil || !c.Link.Enabled) {
			continue
		}
		if c.Link != nil {
			*c.Link = Link{}
		}
		count++
		// Retirement is best effort. A failed physical-state observation
		// never restores the retired permission or stops other removals.
		_ = c.forwarder.drop(fault, trace)
	}
	return count
}

package workspace

import (
	"fmt"
	"maps"
	"slices"
)

type OpenPortItem struct {
	Port  int    `json:"port"`
	State string `json:"state"`
}
type OpenPortResult struct {
	ID            string            `json:"id"`
	OpenPorts     []OpenPortItem    `json:"openPorts"`
	OpenPortNames map[string]string `json:"openPortNames"`
}
type OpenPortWorkspace struct {
	ID        string         `json:"id"`
	Port      int            `json:"port"`
	OpenPorts []OpenPortItem `json:"openPorts"`
}
type OpenPortList struct {
	Workspaces []OpenPortWorkspace `json:"workspaces"`
}

// Observations are inert test data. No listener, process, socket or service
// is queried. PIDs are just synthetic integer labels for ownership comparisons.
type OpenPortListener struct {
	Address string `json:"address"`
	PIDs    []int  `json:"pids"`
}
type OpenPortObservation struct {
	ActiveState string             `json:"activeState"`
	SubState    string             `json:"subState"`
	MainPID     int                `json:"mainPid"`
	Listeners   []OpenPortListener `json:"listeners"`
}

func OpenPortState(o OpenPortObservation) string {
	if len(o.Listeners) > 0 {
		first := o.Listeners[0]
		if o.ActiveState == "active" && o.SubState == "running" && o.MainPID > 1 && len(o.Listeners) == 1 && first.Address == "127.0.0.1" && len(first.PIDs) == 1 && first.PIDs[0] == o.MainPID {
			return "listening"
		}
		return "conflict"
	}
	if o.ActiveState == "failed" {
		return "failed"
	}
	return "stopped"
}

// OpenPortFixture is available to tests only through a direct Go call.
// Occupied is the pre-change inventory. Frames describe the resulting state,
// starting immediately and sampled at one-second intervals on the model clock.
// RevokeFailed simulates failure while removing a port that is no longer in
// the requested set. The old set remains published for audit and retry.
type OpenPortFixture struct {
	SSHPort         int                           `json:"sshPort"`
	Occupied        []int                         `json:"occupied"`
	ScanFailed      bool                          `json:"scanFailed"`
	UnitConflict    bool                          `json:"unitConflict"`
	RevokeFailed    bool                          `json:"revokeFailed"`
	ReconcileFailed bool                          `json:"reconcileFailed"`
	Frames          []map[int]OpenPortObservation `json:"frames"`
}

type openPortSet struct {
	request    OpenPortRequest
	states     map[int]string
	historyLen int
}

func (s openPortSet) state(u *unit, p int) string {
	if len(u.history) == s.historyLen && s.states[p] != "" {
		return s.states[p]
	}
	if u.State == "running" && u.serviceLive {
		return "listening"
	}
	return "stopped"
}

func (s openPortSet) project(u *unit) OpenPortResult {
	r := OpenPortResult{ID: u.ID, OpenPorts: []OpenPortItem{}, OpenPortNames: map[string]string{}}
	if u.retired() {
		return r
	}
	maps.Copy(r.OpenPortNames, s.request.Names)
	for _, p := range s.request.Ports {
		r.OpenPorts = append(r.OpenPorts, OpenPortItem{p, s.state(u, p)})
	}
	return r
}

func (m *Manager) OpenPortStatus(id string) (OpenPortResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	if u == nil {
		return OpenPortResult{}, openPortMissing()
	}
	return u.openPorts.project(u), nil
}

func (m *Manager) OpenPortsList() OpenPortList {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := OpenPortList{Workspaces: []OpenPortWorkspace{}}
	for _, id := range slices.Sorted(maps.Keys(m.records)) {
		u := m.records[id]
		if u.retired() || len(u.openPorts.request.Ports) == 0 {
			continue
		}
		out.Workspaces = append(out.Workspaces, OpenPortWorkspace{id, u.Port, u.openPorts.project(u).OpenPorts})
	}
	return out
}

func (m *Manager) SetOpenPortsJSON(id string, raw []byte) (OpenPortResult, error) {
	return m.SetOpenPortsWithFixture(id, raw, OpenPortFixture{})
}

func (m *Manager) checkOpenPorts(u *unit, req OpenPortRequest, q OpenPortFixture) error {
	owners := map[int]string{}
	count := len(req.Ports)
	for _, other := range m.records {
		if other == u || other.retired() {
			continue
		}
		count += len(other.openPorts.request.Ports)
		for _, p := range other.openPorts.request.Ports {
			owners[p] = other.ID
		}
	}
	if count > maxHostOpenPorts {
		return openPortDenied("整台服务器最多 16 个白名单端口")
	}
	added := func(p int) bool { return !slices.Contains(u.openPorts.request.Ports, p) }
	if q.ScanFailed && slices.ContainsFunc(req.Ports, added) {
		return openPortFailed()
	}
	for _, p := range req.Ports {
		if why := OpenPortReservedReason(p, q.SSHPort); why != "" {
			return openPortDenied(why)
		}
		if owner := owners[p]; owner != "" {
			return openPortDenied(fmt.Sprintf("%d 已经是 %s 的白名单端口", p, owner))
		}
		if added(p) && slices.Contains(q.Occupied, p) {
			return openPortDenied(fmt.Sprintf("服务器上已经有程序在听 %d，换一个端口", p))
		}
	}
	return nil
}

func (s *openPortSet) reconcile(u *unit, q OpenPortFixture) error {
	if q.UnitConflict {
		return &OpenPortError{6, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖"}
	}
	if q.ReconcileFailed {
		return openPortFailed()
	}
	s.historyLen = len(u.history)
	// A running allocation retries stopped observations only, through t=5.
	// A conflict or a failed observation does not fail the batch.
	for i, frame := range q.Frames {
		waiting := false
		s.states = map[int]string{}
		for _, p := range s.request.Ports {
			if o, ok := frame[p]; ok {
				s.states[p] = OpenPortState(o)
			}
			if s.state(u, p) == "stopped" {
				waiting = true
			}
		}
		if u.State != "running" || !waiting || i >= 5 {
			break
		}
	}
	return nil
}

// SetOpenPortsWithFixture stages an entire replacement. One manager lock
// serializes admissions and publication, including rollback of aliases.
func (m *Manager) SetOpenPortsWithFixture(id string, raw []byte, q OpenPortFixture) (OpenPortResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var empty OpenPortResult
	u := m.records[id]
	if u == nil {
		return empty, openPortMissing()
	}
	if u.State != "running" && u.State != "stopped" && u.State != "failed" {
		return empty, openPortDenied("这一套正在创建、启动、停止或拆除，等它做完再改")
	}
	req, err := ParseOpenPorts(raw)
	if err != nil {
		return empty, err
	}
	if err = m.checkOpenPorts(u, req, q); err != nil {
		return empty, err
	}
	if q.RevokeFailed {
		for _, p := range u.openPorts.request.Ports {
			if !slices.Contains(req.Ports, p) {
				return empty, openPortFailed()
			}
		}
	}
	next := openPortSet{request: req}
	if err = next.reconcile(u, q); err != nil {
		return empty, err
	}
	u.openPorts = next
	return next.project(u), nil
}

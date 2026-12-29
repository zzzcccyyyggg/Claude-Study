package workspace

import (
	"reflect"
	"strconv"
	"sync"
)

const egressStep = "代理出口"

// The address fields are deliberately always null. Auth is a compatibility
// flag on a managed record, never a credential or a usable configuration.
type EgressSelection struct {
	Mode string      `json:"mode"`
	Pick *CatalogRef `json:"pick"`
}
type EgressSummary struct {
	Configured bool    `json:"configured"`
	Type       *string `json:"type"`
	Host       *string `json:"host"`
	Port       *int    `json:"port"`
	Auth       bool    `json:"auth"`
	*EgressSelection
}
type EgressDetail struct {
	EgressSelection
	Effective *CatalogRef `json:"effective"`
	Reason    *string     `json:"reason"`
}
type EgressStatus struct {
	EgressSummary
	Pending  bool          `json:"pending,omitempty"`
	Unit     *EgressUnit   `json:"unit"`
	OK       bool          `json:"ok"`
	Health   *EgressHealth `json:"health"`
	Guard    *bool         `json:"guard"`
	Restarts *int          `json:"restarts"`
	Mihomo   *EgressDetail `json:"mihomo,omitempty"`
}
type EgressChange struct {
	ID        string      `json:"id"`
	Result    string      `json:"result"`
	Effective *CatalogRef `json:"effective"`
	Reason    *string     `json:"reason"`
}
type EgressResult struct {
	ID     string        `json:"id"`
	Egress EgressSummary `json:"egress"`
	Result *EgressChange `json:"result,omitempty"`
}

// EgressFixture injects one local failure. It is separate from the command
// body to keep the user-visible managed selection grammar strict.
type EgressFixture struct{ Fault string }
type egressStamp struct {
	mode, source, name string
	version            uint64
}
type egressProfile struct {
	generation uint64
	changed    int64
	observed   egressObservation
	stamp      egressStamp
	failed     bool
}
type EgressState struct {
	mu       sync.Mutex
	revision uint64
	profiles map[string]egressProfile
}

func (e *EgressState) Revision() uint64 { e.mu.Lock(); defer e.mu.Unlock(); return e.revision }
func (e *EgressState) Forget(id string) { e.mu.Lock(); defer e.mu.Unlock(); e.forget(id) }
func (e *EgressState) forget(id string) {
	if _, ok := e.profiles[id]; ok {
		delete(e.profiles, id)
		e.revision++
	}
}
func (e *EgressState) save(id string, p egressProfile) {
	if e.profiles == nil {
		e.profiles = map[string]egressProfile{}
	}
	if !reflect.DeepEqual(e.profiles[id], p) {
		e.profiles[id] = p
		e.revision++
	}
}

// Bind observations to a specific directory choice and source revision.
// Unrelated catalog edits must not erase another workspace's observation.
func egressReference(c *SourceCatalog, id string, now int64) (CatalogReference, egressStamp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.reference(id, now)
	s := egressStamp{mode: r.Mode}
	if r.Effective != nil {
		s.source, s.name = r.Effective.Source, r.Effective.Name
		if src := c.find(s.source); src != nil {
			s.version = src.generation
		}
	}
	return r, s
}

func egressReason(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}
func egressSummary(r CatalogReference) EgressSummary {
	if r.Mode == "" {
		return EgressSummary{}
	}
	kind := "mihomo"
	return EgressSummary{Configured: true, Type: &kind, Auth: true, EgressSelection: &EgressSelection{Mode: r.Mode, Pick: r.Pick}}
}
func (e *EgressState) Status(id string, now int64, m *Manager, c *SourceCatalog) (EgressStatus, error) {
	if m == nil || c == nil || now < 0 {
		return EgressStatus{}, ErrInvalid
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	if u == nil {
		return EgressStatus{}, &SetupError{7, "状态", "编号不存在"}
	}
	return e.status(u, c, now), nil
}
func (e *EgressState) status(u *unit, c *SourceCatalog, now int64) EgressStatus {
	out := EgressStatus{Pending: u.EgressPending}
	p := e.profiles[u.ID]
	if p.generation != u.generation || u.retired() {
		return out
	}
	r, stamp := egressReference(c, u.ID, now)
	out.EgressSummary = egressSummary(r)
	if !out.Configured {
		return out
	}
	o := p.observed
	unit := o.unit
	if unit.Active == "" {
		unit.Active = "unknown"
	}
	if unit.Sub == "" {
		unit.Sub = "unknown"
	}
	out.Unit = &unit
	out.OK = o.running() && o.listening
	if o.guard != nil {
		v := *o.guard
		out.Guard = &v
	}
	if restartCount.MatchString(o.restarts) {
		n, _ := strconv.Atoi(o.restarts)
		out.Restarts = &n
	}
	if p.failed && r.Reason == "" {
		r.Effective = nil
		r.Reason = "not-applied"
	}
	out.Mihomo = &EgressDetail{*out.EgressSelection, r.Effective, egressReason(r.Reason)}
	if o.running() && r.Effective != nil && r.Reason == "" && p.stamp == stamp {
		if h := ParseEgressHealth(o.statusText); egressCurrent(h, p.changed, now) {
			out.Health = h
		}
	}
	return out
}

// CheckStart enforces the pending-selection and protection checks only.
// A failed or inactive worker alone is a degraded, startable observation.
func (e *EgressState) CheckStart(id string, m *Manager) error {
	if m == nil {
		return ErrInvalid
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	if u == nil {
		return &SetupError{7, "状态", "编号不存在"}
	}
	if u.EgressPending {
		return &SetupError{3, egressStep, "尚未完成代理设置，先在代理出口里重新选择"}
	}
	p := e.profiles[id]
	if p.generation == u.generation && p.observed.guard != nil && !*p.observed.guard {
		return egressFailure()
	}
	return nil
}

func egressFailure() error { return &SetupError{6, egressStep, "这一步失败"} }
func badEgress() error     { return &SetupError{2, "参数校验", "代理参数不合法"} }
func parseEgress(raw []byte) (EgressSelection, error) {
	var mode string
	var pick CatalogRef
	if len(raw) > 1024 {
		return EgressSelection{}, badEgress()
	}
	keys, err := requestFields(raw, map[string]any{"mode": &mode, "source": &pick.Source, "name": &pick.Name})
	if err != nil {
		return EgressSelection{}, badEgress()
	}
	switch mode {
	case "follow", "blocked":
		if len(keys) == 1 {
			return EgressSelection{Mode: mode}, nil
		}
	case "pinned":
		if len(keys) == 3 && catalogID.MatchString(pick.Source) && catalogLabel(pick.Name) {
			return EgressSelection{mode, &pick}, nil
		}
	}
	return EgressSelection{}, badEgress()
}

func egressRefError(err error) error {
	switch err {
	case ErrNotFound:
		return &SetupError{7, "Mihomo 出口", "来源或所选节点不存在"}
	case ErrState:
		return &SetupError{3, "Mihomo 出口", "订阅已到期或被撤权，请先更新来源"}
	default:
		return badEgress()
	}
}

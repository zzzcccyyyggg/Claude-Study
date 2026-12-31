package workspace

import "encoding/json"

// OrcaLinkResult records the command reply and its separate observations.
// A failed command may have modified the installed or running service.
type OrcaLinkResult struct {
	Data       map[string]any
	Changed    bool
	Forwarder  ForwarderState
	Reconciled []FWLinkReport
	Trace      []string
	Reassert   bool
}

type orcaLinkObservation struct {
	fault, sample string
	rules         *LinkReconcileInput
}

func parseOrcaLink(op string, raw []byte) (orcaLinkObservation, error) {
	q := orcaLinkObservation{sample: "ok"}
	if len(raw) > 66<<10 {
		return q, ErrInvalid
	}
	var observe bool
	var rules json.RawMessage
	fields := map[string]any{"observe": &observe, "fault": &q.fault}
	if op == "pair" {
		fields["sample"] = &q.sample
	} else {
		fields["rules"] = &rules
	}
	seen, e := requestFields(raw, fields)
	if e != nil || !observe || (seen["fault"] && q.fault == "") {
		return q, ErrInvalid
	}
	if seen["rules"] {
		if q.fault == "reconcile" {
			return q, ErrInvalid
		}
		v, e := ParseLinkReconcileInput(rules)
		if e != nil {
			return q, ErrInvalid
		}
		q.rules = &v
	}
	switch op {
	case "add":
		if oneOfCommandWords(q.fault, "", "baseline", "write", "conflict", "reload", "enable", "reconcile", "start", "inactive") {
			return q, nil
		}
	case "remove":
		if oneOfCommandWords(q.fault, "", "stop", "disable", "delete", "reload", "reconcile") {
			return q, nil
		}
	case "pair":
		if !ValidPairingSample(q.sample) || seen["sample"] && q.fault == "noOffer" {
			return q, ErrInvalid
		}
		if oneOfCommandWords(q.fault, "", "inactive", "noOffer", "conflict", "reload", "rejected", "noCLI", "failed", "cleanup") {
			return q, nil
		}
	}
	return q, ErrInvalid
}

func orcaLinkError(code int, message string) *SetupError {
	return &SetupError{code, "Orca 通道", message}
}

// RunOrcaLink accepts a communication allocation only. The target comes from
// that allocation, and all changes, including partial failures, share its lock.
func (m *Manager) RunOrcaLink(id, op string, raw []byte, egress bool) (out OrcaLinkResult, failure *SetupError) {
	q, e := parseOrcaLink(op, raw)
	if e != nil {
		return out, &SetupError{2, "参数校验", ErrInvalid.Error()}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.records[id]
	if c == nil {
		return out, &SetupError{7, "状态", "编号不存在"}
	}
	if c.Role != Comm || c.Link == nil {
		return out, orcaLinkError(3, "只有通讯区有 Orca 通道")
	}
	before, service := *c.Link, c.forwarder
	defer func() {
		out.Forwarder = c.forwarder
		out.Changed = before != *c.Link || service != c.forwarder
		out.Reassert = failure == nil && op != "pair"
	}()
	if op == "pair" && !before.Enabled {
		return out, orcaLinkError(3, "通道还没有开通，先执行 orcalink add")
	}
	w := m.records[c.Target]
	if op != "remove" {
		if _, _, e = m.endpoints(id); e != nil {
			return out, orcaLinkError(3, "通讯区的目标工作区不存在，或已经拆除")
		}
		if op == "pair" {
			failure = pairOrcaLink(c, w, q, &out.Trace)
			if failure == nil {
				out.Data = map[string]any{"id": id, "target": c.Target, "paired": true}
			}
			return out, failure
		}
		if q.fault == "baseline" {
			return out, orcaLinkError(3, "防火墙基线不在")
		}
	}

	var inventory LinkReconcileInput
	if q.rules == nil {
		inventory.Current = m.wantedLinkRules()
	} else {
		inventory = *q.rules
	}
	// Once an add reaches rule reconciliation, rollback sees its partially
	// changed inventory. Failures before that point still trigger cleanup.
	reconcile := func(force bool) FWLinkReport {
		out.Trace = append(out.Trace, "reconcile")
		report, next, err := m.reconcileLinkState(inventory)
		if err != nil {
			report = FWLinkReport{}
		} else if force {
			report.OK, report.Added, report.Removed = false, 0, 0
		} else {
			inventory = next
		}
		out.Reconciled = append(out.Reconciled, report)
		return report
	}
	if op == "remove" {
		*c.Link = Link{}
		report := reconcile(q.fault == "reconcile")
		if failure = c.forwarder.drop(q.fault, &out.Trace); failure != nil {
			return out, failure
		}
		if report.Table != nil && *report.Table && !report.OK {
			return out, orcaLinkError(6, "规则没有删干净")
		}
		out.Data = map[string]any{"id": id, "enabled": false, "removed": report.Removed}
		return out, nil
	}
	var report FWLinkReport
	failure = c.forwarder.install(w.Port, q.fault, &out.Trace)
	if failure == nil {
		c.Link.Enabled = true
		report = reconcile(q.fault == "reconcile")
		if !report.OK || report.Wanted < 1 {
			failure = orcaLinkError(6, "规则没有加上")
		}
	}
	if failure != nil {
		if !before.Enabled {
			*c.Link = before
			reconcile(false)
			// A conflict represents an unmanaged definition. Never remove it.
			cleanup := ""
			if q.fault == "conflict" {
				cleanup = q.fault
			}
			if drop := c.forwarder.drop(cleanup, &out.Trace); drop != nil {
				failure = drop
			}
		}
		return out, failure
	}
	active := c.State == "running" && c.forwarder.start(q.fault, &out.Trace)
	out.Data = map[string]any{"id": id, "target": w.ID, "enabled": true, "rules": report.Wanted, "forwarder": active, "egress": egress}
	return out, nil
}

func pairOrcaLink(c, w *unit, q orcaLinkObservation, trace *[]string) *SetupError {
	if !livePair(c, w) {
		return orcaLinkError(3, "通讯区和它的目标工作区都要在运行")
	}
	// The original pairing command checks only the observed process.
	// A reported success can set the record while the old port is still
	// running. Actual routing and automatic pairing also require Ready.
	if !c.forwarder.active(q.fault, trace) {
		return orcaLinkError(3, "通讯区里的转发没有在运行")
	}
	forwarderStep(trace, "offer")
	sample := q.sample
	if q.fault == "noOffer" {
		sample = "browser-only"
	}
	v, e := pairingSample(w.Record, sample)
	if failure, ok := e.(*SetupError); ok {
		return failure
	}
	if e != nil || !v.Pairing || v.Port != w.Port {
		return orcaLinkError(6, "目标工作区没有可用的配对链接")
	}
	if failure := c.forwarder.pair(q.fault, trace); failure != nil {
		return failure
	}
	c.Link.Paired = true
	return nil
}

// A native seed has no runtime observations. It can represent only a
// healthy enabled service or a disabled absent one. Interrupted operations
// stay in the replay journal until explicitly recovered.
func expectedForwarder(c, w *unit) ForwarderState {
	if !c.Link.Enabled {
		return ForwarderState{}
	}
	s := ForwarderState{Installed: true, Enabled: true, Port: w.Port}
	if c.State == "running" {
		s.Running = true
		s.ActivePort = w.Port
	}
	return s
}

// BeginLegacyOrcaReplay scopes the original port comparison to a historical
// transcript. The caller ends replay before admitting the first new event.
// Neither the recorded messages nor their outcome hashes are modified.
func (m *Manager) BeginLegacyOrcaReplay() func() bool {
	m.mu.Lock()
	m.legacyOrcaReplay = true
	m.mu.Unlock()
	return func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !m.legacyOrcaReplay {
			return false
		}
		m.legacyOrcaReplay = false
		changed := false
		for _, c := range m.records {
			if c.Role != Comm || c.Link == nil || !c.Link.Paired {
				continue
			}
			w := m.records[c.Target]
			s := c.forwarder
			if w == nil || w.generation != c.targetGeneration || s.Port != w.Port || (s.Running && s.ActivePort != w.Port) {
				c.Link.Paired = false
				changed = true
			}
		}
		return changed
	}
}

func (m *Manager) routeForwarderReady(s ForwarderState, port int) bool {
	return s.Ready(port) || m.legacyOrcaReplay && s.Installed && s.Enabled && s.Running
}

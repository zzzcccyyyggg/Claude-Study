package workspace

import "encoding/json"

// FileLinkResult keeps the original command response separate from local
// diagnostics. A failed operation may still revoke a persisted permission.
type FileLinkResult struct {
	Data       map[string]any
	Changed    bool
	Reconciled []FWLinkReport
	Reassert   bool
}

const fileLinkStep = "文件互传通道"

type fileLinkObservation struct {
	fault     string
	inventory *LinkReconcileInput
}

func parseFileLink(operation string, raw []byte) (fileLinkObservation, error) {
	var q fileLinkObservation
	if len(raw) > 66<<10 {
		return q, ErrInvalid
	}
	var observe bool
	var rules json.RawMessage
	fields, err := requestFields(raw, map[string]any{"observe": &observe, "fault": &q.fault, "rules": &rules})
	if err != nil || !observe || (fields["fault"] && q.fault == "") {
		return q, ErrInvalid
	}
	if fields["rules"] {
		if operation == "key" || q.fault == "reconcile" {
			return q, ErrInvalid
		}
		v, err := ParseLinkReconcileInput(rules)
		if err != nil {
			return q, err
		}
		q.inventory = &v
	}
	switch operation {
	case "add":
		if oneOfCommandWords(q.fault, "", "baseline", "reconcile") {
			return q, nil
		}
	case "remove":
		if oneOfCommandWords(q.fault, "", "cleanup", "reconcile") {
			return q, nil
		}
	case "key":
		if oneOfCommandWords(q.fault, "", "stopped", "noHost", "generate", "register", "conflict", "reload", "delivery", "rejected") {
			return q, nil
		}
	}
	return q, ErrInvalid
}

func fileLinkError(code int, message string) *SetupError {
	return &SetupError{code, fileLinkStep, message}
}

// RunFileLink simulates the complete command under a single allocation
// lock. Only a registration bit is retained. There are no credentials,
// temporary files, external commands, or caller-selectable destinations.
func (m *Manager) RunFileLink(id, operation string, raw []byte, egress bool) (out FileLinkResult, failure *SetupError) {
	q, err := parseFileLink(operation, raw)
	if err != nil {
		return out, &SetupError{2, "参数校验", ErrInvalid.Error()}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.records[id]
	if c == nil {
		return out, &SetupError{7, "状态", "编号不存在"}
	}
	if c.Role != Comm || c.Xfer == nil {
		return out, fileLinkError(3, "只有通讯区有文件互传通道")
	}
	before, registered := *c.Xfer, c.fileRegistered
	defer func() {
		out.Changed = before != *c.Xfer || registered != c.fileRegistered
		out.Reassert = failure == nil && operation != "key"
	}()
	if operation == "key" && !before.Enabled {
		return out, fileLinkError(3, "通道还没有开通，先执行 filelink add")
	}
	if operation != "remove" {
		_, w, e := m.endpoints(id)
		if e != nil {
			return out, fileLinkError(3, "通讯区的目标工作区不存在，或已经拆除")
		}
		if operation == "key" {
			out.Data, failure = m.deliverFileGrant(c, w, q.fault)
			return out, failure
		}
		if q.fault == "baseline" {
			return out, fileLinkError(3, "防火墙基线不在")
		}
		if _, _, e = m.fileEndpoints(id); e != nil {
			return out, fileLinkError(3, "目标工作区的文件通道被关掉了（组件开关），先把它打开")
		}
	}

	// An omitted inventory describes a consistent system before the change.
	// An explicit empty inventory simulates a restart with no link entries.
	var observed LinkReconcileInput
	if q.inventory == nil {
		observed.Current = m.wantedLinkRules()
	} else {
		observed = *q.inventory
	}
	if operation == "add" {
		c.Xfer.Enabled = true
	} else {
		*c.Xfer = Xfer{}
	}
	report, next, e := m.reconcileLinkState(observed)
	if e != nil {
		*c.Xfer = before
		return out, &SetupError{2, "参数校验", ErrInvalid.Error()}
	}
	if q.fault == "reconcile" {
		report.OK, report.Added, report.Removed = false, 0, 0
		next = observed
	}
	out.Reconciled = append(out.Reconciled, report)
	if operation == "add" {
		if !report.OK || report.Wanted < 1 {
			// A re-add failure must not withdraw an older working grant.
			if !before.Enabled {
				*c.Xfer = before
				rollback, _, err := m.reconcileLinkState(next)
				if err != nil {
					rollback = FWLinkReport{}
				}
				out.Reconciled = append(out.Reconciled, rollback)
			}
			return out, fileLinkError(6, "规则没有加上")
		}
		out.Data = map[string]any{"id": id, "target": c.Target, "enabled": true, "rules": 3, "keyed": c.Xfer.Keyed, "egress": egress}
		return out, nil
	}

	// Cleanup is attempted even if rule removal failed. A leftover
	// registration can consume a slot but never authorizes a transfer.
	if q.fault == "cleanup" {
		return out, fileLinkError(6, "规则已经撤掉，但目标上的钥匙没有删干净")
	}
	removed := 0
	if registered {
		c.fileRegistered = false
		removed = 1
	}
	if report.Table != nil && *report.Table && !report.OK {
		return out, fileLinkError(6, "规则没有删干净")
	}
	out.Data = map[string]any{"id": id, "enabled": false, "keyRemoved": removed}
	return out, nil
}

func (m *Manager) deliverFileGrant(c, w *unit, fault string) (map[string]any, *SetupError) {
	if c.State != "running" || w.State != "running" || !c.serviceLive {
		return nil, fileLinkError(3, "通讯区和它的目标工作区都要在运行")
	}
	// filelink._files_unit_running checks the service, not its listener.
	if fault == "stopped" || !w.serviceLive || !fileObservation(w).running() {
		return nil, fileLinkError(3, "目标工作区的文件通道没有在运行")
	}
	if fault == "noHost" {
		return nil, fileLinkError(3, "目标工作区的文件通道还没有主机公钥")
	}
	if fault == "generate" {
		return nil, fileLinkError(6, "没能生成钥匙")
	}
	if fault == "register" || !c.fileRegistered && len(m.fileSummary(w, FileObservation{}).Files.Keys) >= fileGrantLimit {
		return nil, &SetupError{3, "文件通道", "最多登记 5 把公钥，先清除不用的"}
	}

	// After replacement the old registration is gone even if delivery
	// fails. The original record keeps its old keyed flag in that case.
	c.fileRegistered = false
	switch fault {
	case "conflict":
		return nil, &SetupError{6, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖"}
	case "reload":
		return nil, fileLinkError(6, "这一步失败")
	case "rejected":
		return nil, fileLinkError(6, "交给通讯区的钥匙或目标不对")
	case "delivery":
		return nil, fileLinkError(6, "钥匙没有交给通讯区")
	}
	c.fileRegistered = true
	c.Xfer.Keyed = true
	return map[string]any{"id": c.ID, "target": w.ID, "keyed": true, "fingerprint": "offline"}, nil
}

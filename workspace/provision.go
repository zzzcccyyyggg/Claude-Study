package workspace

// These operations consume observations only. The historical Provision
// and Destroy entry points retain their original projection for old logs.
type ProvisionResult struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Changed bool   `json:"-"`
}

type provisionObservation struct {
	osFailed, firewallFailed, bridgeMissing bool
	owner, failStep                         string
}

func badLifecycleInput() error { return &SetupError{2, "参数校验", "参数不合法"} }

func parseProvision(raw []byte) (provisionObservation, error) {
	var q provisionObservation
	if len(raw) == 0 {
		return q, nil
	}
	if len(raw) > 1024 {
		return q, badLifecycleInput()
	}
	_, err := requestFields(raw, map[string]any{"osFailed": &q.osFailed, "firewallFailed": &q.firewallFailed,
		"bridgeMissing": &q.bridgeMissing, "owner": &q.owner, "failStep": &q.failStep})
	if err != nil {
		return q, badLifecycleInput()
	}
	switch q.owner {
	case "", "missing", "owned", "foreign", "invalid":
	default:
		return q, badLifecycleInput()
	}
	switch q.failStep {
	case "", "整机软件包", "通讯区软件", "用户", "无 sudo 检查", "生成脚本", "渲染", "单元文件冲突", "生成单元", "微信桥开关", "重载 systemd", "内部错误":
	default:
		return q, badLifecycleInput()
	}
	return q, nil
}

func lifecycleFailure(step string) *SetupError {
	msg := "这一步失败"
	switch step {
	case "单元文件冲突":
		msg = "已有同名文件不是本系统生成的，不覆盖"
	case "无 sudo 检查":
		msg = "无 sudo 检查未通过"
	case "内部错误":
		msg = "程序内部错误"
	}
	return &SetupError{6, step, msg}
}

// The stored failed step is restricted to the state module's vocabulary.
// The caller still receives the more precise communication-stage error.
func (u *unit) failLifecycle(e *SetupError) {
	u.move("failed")
	step := e.Step
	if step == "通讯区软件" || step == "微信桥开关" {
		step = "内部错误"
	}
	u.setup.failedStep = step
	u.setup.failureIndex = len(u.history)
}

func (q provisionObservation) failure(u *unit) *SetupError {
	if q.failStep == "整机软件包" {
		return lifecycleFailure(q.failStep)
	}
	if u.Role == Comm {
		if q.failStep == "通讯区软件" {
			return lifecycleFailure(q.failStep)
		}
		if q.bridgeMissing {
			return &SetupError{3, "通讯区软件", "没有装微信桥（重新安装 workspace-ctl）"}
		}
	}
	// The compatibility identity is recognized by its workspace ID. A
	// custom identity also has to pass the ownership check.
	if q.owner == "foreign" && u.User != u.ID {
		return &SetupError{6, "用户", "服务器上已经有这个用户名，不是本系统建的，不接管"}
	}
	if q.owner == "invalid" {
		return lifecycleFailure("用户")
	}
	switch q.failStep {
	case "", "通讯区软件":
		return nil
	case "微信桥开关":
		if u.Role != Comm {
			return nil
		}
	}
	return lifecycleFailure(q.failStep)
}

// ProvisionObserved serializes checks and changes on the existing
// allocation. A running workspace is a successful no-op. Admission
// failures preserve the previous record, including any earlier diagnosis.
func (m *Manager) ProvisionObserved(id string, raw []byte) (ProvisionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return ProvisionResult{}, setupUnknown()
	}
	result := ProvisionResult{ID: id, State: u.State}
	q, err := parseProvision(raw)
	if err != nil {
		return result, err
	}
	switch u.State {
	case "running":
		return result, nil
	case "allocating", "stopped", "failed":
	default:
		return result, &SetupError{3, "状态", "当前状态不能创建"}
	}
	if q.osFailed || q.firewallFailed {
		return result, &SetupError{3, "整机准备", "防火墙或系统检查未通过"}
	}
	u.move("provisioning")
	result.Changed = true
	if fault := q.failure(u); fault != nil {
		u.failLifecycle(fault)
		result.State = u.State
		return result, fault
	}
	u.move("stopped")
	result.State = u.State
	return result, nil
}

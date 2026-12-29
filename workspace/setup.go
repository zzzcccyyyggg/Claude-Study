package workspace

import "slices"

// SetupInput is a synthetic observation of a single attempt. Zero values
// represent a healthy fixture. No host object or package is touched.
type SetupInput struct {
	OSFailed        bool                `json:"osFailed,omitempty"`
	FirewallFailed  bool                `json:"firewallFailed,omitempty"`
	NoSetupUnit     bool                `json:"noSetupUnit,omitempty"`
	HostPackages    *HostPackageRequest `json:"hostPackages,omitempty"`
	CommPackages    *CommPackageRequest `json:"commPackages,omitempty"`
	NetworkFailed   bool                `json:"networkFailed,omitempty"`
	IsolationFailed bool                `json:"isolationFailed,omitempty"`
	EgressUnhealthy bool                `json:"egressUnhealthy,omitempty"`
	UnitConflict    bool                `json:"unitConflict,omitempty"`
	StartFailed     bool                `json:"startFailed,omitempty"`
	ResultMissing   bool                `json:"resultMissing,omitempty"`
	ExitCode        int                 `json:"exitCode,omitempty"`
	NPMBusy         bool                `json:"npmBusy,omitempty"`
	CheckFailed     bool                `json:"checkFailed,omitempty"`
	CheckedAt       int64               `json:"checkedAt,omitempty"`
	Latest          map[string]string   `json:"latest,omitempty"`
}

// SetupError carries only fixed diagnostics from the operation.
type SetupError struct {
	Code    int    `json:"code"`
	Step    string `json:"step"`
	Message string `json:"message"`
}

func (e *SetupError) Error() string { return e.Message }
func (e *SetupError) Unwrap() error {
	switch e.Code {
	case 2:
		return ErrInvalid
	case 7:
		return ErrNotFound
	case 3:
		if e.Step != "状态" {
			return ErrDenied
		}
	}
	return ErrState
}

type SetupResult struct {
	ID           string   `json:"id"`
	State        string   `json:"state"`
	SetupVersion int      `json:"setupVersion"`
	SetupMissing []string `json:"setupMissing"`
}

type SetupView struct {
	Record
	SetupVersion int           `json:"setupVersion"`
	SetupMissing []string      `json:"setupMissing"`
	Agents       []AgentStatus `json:"agents"`
	AgentsBroken []string      `json:"agentsBroken"`
	FailedStep   *string       `json:"failedStep"`
}

type setupState struct {
	version      int
	missing      []string
	agents       [4]agentState
	unreadable   bool
	failedStep   string
	failureIndex int
}

func setupUnknown() *SetupError { return &SetupError{7, "状态", "编号不存在"} }
func setupPlatform(q SetupInput) *SetupError {
	if q.OSFailed || q.FirewallFailed {
		return &SetupError{3, "整机准备", "防火墙或系统检查未通过"}
	}
	return nil
}

func setupNetwork(u *unit, q SetupInput) *SetupError {
	switch {
	case u.EgressPending:
		return &SetupError{3, "代理出口", "尚未完成代理设置，先在代理出口里重新选择"}
	case q.NetworkFailed:
		return &SetupError{6, "网络", "这一步失败"}
	case q.IsolationFailed:
		return &SetupError{6, "网络隔离", "这一步失败"}
	}
	return nil
}

// Provision and Create are the two ways to establish a setup unit. An
// allocating -> failed -> stopped history alone is insufficient.
func provisioned(u *unit) bool {
	for i := 1; i < len(u.history); i++ {
		if u.history[i-1] == "provisioning" && u.history[i] == "stopped" {
			return true
		}
	}
	return false
}

// SetupMissing decodes the original 100 + mask convention. Bit 3 is
// reserved. Bare 100 and out-of-range or reserved statuses mean failure.
func SetupMissing(code int) ([]string, bool) {
	if code == 0 {
		return []string{}, true
	}
	mask := code - 100
	if code <= 100 || code > 131 || mask&8 != 0 {
		return nil, false
	}
	missing := []string{}
	for _, a := range setupAgents {
		if mask&a.bit != 0 {
			missing = append(missing, a.id)
		}
	}
	return missing, true
}

func (m *Manager) Setup(id string, q SetupInput) (SetupResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return SetupResult{}, setupUnknown()
	}
	switch u.State {
	case "running":
		return SetupResult{}, &SetupError{3, "状态", "先停止这一套再安装环境"}
	case "stopped", "failed":
	default:
		return SetupResult{}, &SetupError{3, "状态", "当前状态不能安装环境"}
	}
	if e := setupPlatform(q); e != nil {
		return SetupResult{}, e
	}
	if q.NoSetupUnit || !provisioned(u) {
		return SetupResult{}, &SetupError{3, "环境安装", "先执行 provision"}
	}
	if q.HostPackages != nil && !CheckHostPackages(*q.HostPackages).Ready {
		return SetupResult{}, &SetupError{3, "整机软件包", "整机软件包没有装好，先执行 host-packages"}
	}
	if u.Role == Comm && q.CommPackages != nil && !CheckCommPackages(*q.CommPackages).Ready {
		return SetupResult{}, &SetupError{3, "通讯区软件", "通讯区软件没有准备好，先执行 comm-packages"}
	}
	u.move("provisioning")
	fail := func(e *SetupError) (SetupResult, error) {
		u.move("failed")
		u.setup.failedStep = e.Step
		u.setup.failureIndex = len(u.history)
		return SetupResult{}, e
	}
	if e := setupNetwork(u, q); e != nil {
		return fail(e)
	}
	if q.EgressUnhealthy {
		return fail(&SetupError{3, "代理出口", "所选代理出口不可用，请修复或另选出口后重试安装环境"})
	}
	if q.StartFailed {
		return fail(&SetupError{6, "环境安装", "环境安装没有成功"})
	}
	if q.ResultMissing {
		return fail(&SetupError{6, "环境安装", "读不到安装结果"})
	}
	missing, ok := SetupMissing(q.ExitCode)
	if !ok {
		return fail(&SetupError{6, "环境安装", "环境安装没有成功"})
	}
	if u.Role != Comm {
		missing = u.setup.batch(q, missing, false)
	}
	u.setup.version = 1
	u.setup.missing = missing
	u.setup.failedStep = ""
	u.move("stopped")
	return SetupResult{id, u.State, u.setup.version, slices.Clone(missing)}, nil
}

// SetupStatus is detached from mutable state. It includes the original
// installation summary and a separate current view of agent availability.
func (m *Manager) SetupStatus(id string) (SetupView, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	if u == nil {
		return SetupView{}, setupUnknown()
	}
	r := u.agentResult()
	view := SetupView{Record: u.clone(), SetupVersion: u.setup.version, SetupMissing: r.SetupMissing,
		Agents: r.Agents, AgentsBroken: r.AgentsBroken}
	if u.State == "failed" && u.setup.failureIndex == len(u.history) {
		step := u.setup.failedStep
		view.FailedStep = &step
	}
	return view, nil
}

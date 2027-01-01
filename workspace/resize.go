package workspace

import "errors"

var (
	ErrUnitConflict = errors.New("资源单元不归工作区管理")
	ErrResizeFailed = errors.New("更新资源失败")
)

// Resources is the response to a successful update. An update does not
// advance the lifecycle state, even when repairing a failed workspace.
type Resources struct {
	ID       string `json:"id"`
	CPUs     int    `json:"cpus"`
	MemoryMB int    `json:"memoryMB"`
}

type UnitQuota struct {
	CPUPercent, MemoryHighMB, MemoryMaxMB, TasksMax int
}

// ResourceUnit models only fields affected by CPU or memory. A missing
// unit stays absent. A matching unit needs no write, regardless of ownership.
type ResourceUnit struct {
	Present, Managed, WriteFailed bool
	Quota                         UnitQuota
}

// ResizeUnits is a value snapshot, scoped to the current operation. The
// flags allow deterministic failures without any host callbacks or files.
type ResizeUnits struct {
	Service, Slice, Files      ResourceUnit
	ReloadFailed, CommitFailed bool
}

func (m *Manager) SetResources(id string, cpus, memoryMB int) (Resources, error) {
	r, _, err := m.resize(Resources{id, cpus, memoryMB}, nil, false, ResizeUnits{}, false)
	return r, err
}

func (m *Manager) SetResourcesJSON(id string, raw []byte) (Resources, error) {
	r, _, err := m.resize(Resources{ID: id}, raw, true, ResizeUnits{}, false)
	return r, err
}

// ResizeWithUnits applies the same transaction to optional synthetic unit
// records. On any failure the returned snapshot equals the original.
func (m *Manager) ResizeWithUnits(id string, cpus, memoryMB int, before ResizeUnits) (ResizeUnits, error) {
	_, after, err := m.resize(Resources{id, cpus, memoryMB}, nil, false, before, false)
	return after, err
}

// ResizeObserved preserves the command's exit code, stage and failure priority.
// The lower-level setters retain their existing sentinel error contracts.
func (m *Manager) ResizeObserved(id string, raw []byte, before ResizeUnits) (Resources, ResizeUnits, error) {
	return m.resize(Resources{ID: id}, raw, true, before, true)
}

func resourceQuotas(cpus, memoryMB int) (UnitQuota, UnitQuota) {
	core := UnitQuota{CPUPercent: cpus * 100, MemoryHighMB: memoryMB * 5 / 6,
		MemoryMaxMB: memoryMB, TasksMax: max(1024, cpus*512)}
	files := UnitQuota{MemoryMaxMB: min(memoryMB, max(256, memoryMB/4)), TasksMax: core.TasksMax}
	return core, files
}

func decodeResourceUpdate(q *Resources, raw []byte) bool {
	if len(raw) > 512 {
		return false
	}
	keys, err := requestFields(raw, map[string]any{"cpus": &q.CPUs, "memoryMB": &q.MemoryMB})
	return err == nil && len(keys) == 2 && q.CPUs >= 1 && q.CPUs <= 1_000_000_000 &&
		q.MemoryMB >= 1 && q.MemoryMB <= 1_000_000_000
}

func (m *Manager) resize(q Resources, raw []byte, decode bool, before ResizeUnits, diagnostics bool) (Resources, ResizeUnits, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fail := func(cause error, code int, step, message string) (Resources, ResizeUnits, error) {
		if diagnostics {
			cause = &SetupError{Code: code, Step: step, Message: message}
		}
		return Resources{}, before, cause
	}
	u := m.records[q.ID]
	if u == nil {
		return fail(ErrNotFound, 7, "状态", "编号不存在")
	}
	if u.State != "stopped" && u.State != "failed" {
		return fail(ErrState, 3, "状态", "运行中要先停止，再改资源")
	}
	if decode && !decodeResourceUpdate(&q, raw) {
		return fail(ErrInvalid, 2, "参数校验", "资源参数不合法")
	}
	l := m.limits
	if l.CPUs < 1 {
		return fail(ErrInvalid, 3, "资源检查", "读不到整机的核数")
	}
	if q.CPUs < 1 || q.CPUs > min(l.CPUs, 1024) {
		return fail(ErrInvalid, 3, "资源检查", "核数要在 1 到整机核数之间")
	}
	if q.MemoryMB < 1024 || q.MemoryMB > min(l.MemoryMB-l.ReservedMB, 16<<20) {
		return fail(ErrInvalid, 3, "资源检查", "内存要在最小值和整机可分配量之间")
	}
	if u.State == "stopped" && q.CPUs == u.CPUs && q.MemoryMB == u.MemoryMB {
		return fail(ErrState, 3, "修改资源", "资源没有变化")
	}

	// Stage changes in a private copy. Only publish after the simulated
	// reload and state write both succeed, including a no-file repair.
	after := before
	core, files := resourceQuotas(q.CPUs, q.MemoryMB)
	failedStep := func() (Resources, ResizeUnits, error) {
		return fail(ErrResizeFailed, 6, "修改资源", "这一步失败")
	}
	for _, step := range []struct {
		unit *ResourceUnit
		want UnitQuota
	}{
		{&after.Service, core}, {&after.Slice, core}, {&after.Files, files},
	} {
		if !step.unit.Present || step.unit.Quota == step.want {
			continue
		}
		if !step.unit.Managed {
			return fail(ErrUnitConflict, 6, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
		}
		if step.unit.WriteFailed {
			return failedStep()
		}
		step.unit.Quota = step.want
	}
	if after.ReloadFailed || after.CommitFailed {
		return failedStep()
	}
	u.CPUs, u.MemoryMB = q.CPUs, q.MemoryMB
	return q, after, nil
}

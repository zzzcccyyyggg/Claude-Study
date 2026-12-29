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
	r, _, err := m.resize(Resources{id, cpus, memoryMB}, nil, false, ResizeUnits{})
	return r, err
}

func (m *Manager) SetResourcesJSON(id string, raw []byte) (Resources, error) {
	r, _, err := m.resize(Resources{ID: id}, raw, true, ResizeUnits{})
	return r, err
}

// ResizeWithUnits applies the same transaction to optional synthetic unit
// records. On any failure the returned snapshot equals the original.
func (m *Manager) ResizeWithUnits(id string, cpus, memoryMB int, before ResizeUnits) (ResizeUnits, error) {
	_, after, err := m.resize(Resources{id, cpus, memoryMB}, nil, false, before)
	return after, err
}

func (m *Manager) resize(q Resources, raw []byte, decode bool, before ResizeUnits) (Resources, ResizeUnits, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[q.ID]
	if u == nil {
		return Resources{}, before, ErrNotFound
	}
	if u.State != "stopped" && u.State != "failed" {
		return Resources{}, before, ErrState
	}
	if decode {
		if len(raw) > 512 {
			return Resources{}, before, ErrInvalid
		}
		keys, err := requestFields(raw, map[string]any{"cpus": &q.CPUs, "memoryMB": &q.MemoryMB})
		if err != nil || len(keys) != 2 {
			return Resources{}, before, ErrInvalid
		}
	}
	l := m.limits
	if q.CPUs < 1 || q.CPUs > min(l.CPUs, 1024) || q.MemoryMB < 1024 || q.MemoryMB > min(l.MemoryMB-l.ReservedMB, 16<<20) {
		return Resources{}, before, ErrInvalid
	}
	if u.State == "stopped" && q.CPUs == u.CPUs && q.MemoryMB == u.MemoryMB {
		return Resources{}, before, ErrState
	}

	// Stage changes in a private copy. Only publish after the simulated
	// reload and state write both succeed, including a no-file repair.
	after := before
	core := UnitQuota{
		CPUPercent: q.CPUs * 100, MemoryHighMB: q.MemoryMB * 5 / 6,
		MemoryMaxMB: q.MemoryMB, TasksMax: max(1024, q.CPUs*512),
	}
	files := UnitQuota{MemoryMaxMB: max(256, q.MemoryMB/4), TasksMax: core.TasksMax}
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
			return Resources{}, before, ErrUnitConflict
		}
		if step.unit.WriteFailed {
			return Resources{}, before, ErrResizeFailed
		}
		step.unit.Quota = step.want
	}
	if after.ReloadFailed || after.CommitFailed {
		return Resources{}, before, ErrResizeFailed
	}
	u.CPUs, u.MemoryMB = q.CPUs, q.MemoryMB
	return q, after, nil
}

package vmagent

import "wscompute/station"

// SetLocalSettings receives host-clamped desktop limits. A smaller budget
// stops new starts but never cancels tasks which still have permission.
// The owner must stop the guest if its existing reservation no longer fits.
func (j *FixedJobs) SetLocalSettings(cfg station.Settings, task, script bool) (stopGuest bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.applyLimitsLocked(cfg, task, script)
	return j.reservedMB > j.limits.MemoryMB
}

func (j *FixedJobs) applyLimitsLocked(cfg station.Settings, task, script bool) {
	j.setPermissionsLocked(task, script)
	// No owner slices, permissions, paths or host observations cross this
	// boundary. The caller has already applied the actual fixture's bounds.
	before := j.limits
	j.limits = station.Settings{MaxJobs: cfg.MaxJobs, CPUPercent: cfg.CPUPercent, MemoryMB: cfg.MemoryMB}.Limits(0, 0)
	if before.MaxJobs != j.limits.MaxJobs || before.MemoryMB != j.limits.MemoryMB {
		j.scheduleLocked()
		j.notify()
	}
}

// ResourceLimits is only for the local power controller's next boot.
func (j *FixedJobs) ResourceLimits() station.Settings {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.limits
}

// ReserveVM races under the same lock as scheduleLocked. A worker in the
// process of cancelling still owns its slot until it has actually finished.
func (j *FixedJobs) ReserveVM(mb int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	switch {
	case j.closed || j.running != 0 || j.reservedMB != 0:
		return &station.PowerError{Code: "busy", Message: "请等待当前任务或虚拟机操作完成"}
	case mb <= 0 || mb > j.limits.MemoryMB:
		return &station.PowerError{Code: "memory", Message: "算力站内存上限不足以容纳虚拟机和 QEMU"}
	}
	j.reservedMB = mb
	return nil
}

// ReleaseVM never grants a tier or requeues a cancelled row.
func (j *FixedJobs) ReleaseVM() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.reservedMB != 0 {
		j.reservedMB = 0
		j.scheduleLocked()
		j.notify()
	}
}

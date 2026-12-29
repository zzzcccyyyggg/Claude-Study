package station

import "errors"

const (
	QEMUReserveMB = 512
	MinGuestMB    = 1024
	DesktopMinMB  = 3072
	maxDiskGB     = 65536
	gib           = int64(1 << 30)
)

// HostFacts supplies observations without opening a physical disk, probing the
// host or changing its limits. DiskBytes is allocated usage, not the disk cap.
type HostFacts struct {
	MemoryMB  int   `json:"memory_mb"`
	CPUCount  int   `json:"cpu_count"`
	DiskBytes int64 `json:"disk_bytes"`
	FreeBytes int64 `json:"free_bytes"`
	HasDisk   bool  `json:"has_disk"`
}

func valueOr[T any](v *T, fallback T) T {
	if v != nil {
		return *v
	}
	return fallback
}

// VMResources combines Settings.limits with vmResourceState and vmConfig.
// RunningMemoryMB and CPUs refer to the live guest and are filled at boot.
func (s Settings) VMResources(h HostFacts, p VMResourcePatch) VMResourceState {
	l := s.Limits(h.MemoryMB, h.CPUCount)
	capMB := max(0, l.MemoryMB-QEMUReserveMB)
	def := min(4096, max(MinGuestMB, l.MemoryMB/2))
	const limit = (maxDiskGB + 5) * gib
	used := min(limit, max(0, h.DiskBytes))
	free := min(limit, max(0, h.FreeBytes))
	return VMResourceState{
		DesktopGeometry: valueOr(p.DesktopGeometry, "1600x900"),
		DesktopDPI:      valueOr(p.DesktopDPI, "120"),
		MemoryMB:        min(capMB, valueOr(p.MemoryMB, def)), MaxMemoryMB: capMB,
		DiskGB: valueOr(p.DiskGB, 30), IdleMinutes: valueOr(p.IdleMinutes, 10),
		UsedBytes: h.DiskBytes, HasDisk: h.HasDisk, CanClear: h.HasDisk,
		MinDiskGB: max(10, int((used+gib-1)/gib)),
		MaxDiskGB: min(maxDiskGB, max(0, int((used+free)/gib)-5)),
	}
}

func (s Settings) guestCPUs(h HostFacts) int {
	p := s.Limits(h.MemoryMB, h.CPUCount).CPUPercent
	return min(1024, max(1, h.CPUCount*p/100))
}

// ApplyPatch returns the complete new preferences or the unchanged old value.
// The existing running allocation is left alone on a pending memory change.
func (p VMResourcePatch) ApplyPatch(next VMResourcePatch, view VMConfigView) (VMResourcePatch, error) {
	if next == (VMResourcePatch{}) {
		return p, errors.New("未指定要保存的设置")
	}
	invalidScreen := errors.New("桌面尺寸或缩放档位无效")
	out := p
	if v := next.DesktopGeometry; v != nil {
		switch *v {
		case "1600x900", "1920x1080", "2560x1440":
		default:
			return p, invalidScreen
		}
		out.DesktopGeometry = copyValue(*v)
	}
	if v := next.DesktopDPI; v != nil {
		switch *v {
		case "96", "120", "144":
		default:
			return p, invalidScreen
		}
		out.DesktopDPI = copyValue(*v)
	}
	if v := next.IdleMinutes; v != nil {
		switch *v {
		case 0, 5, 10, 30, 60:
		default:
			return p, errors.New("空闲关机时间无效")
		}
		out.IdleMinutes = copyValue(*v)
	}
	if v := next.MemoryMB; v != nil {
		if *v < MinGuestMB || *v > view.MaxMemoryMB {
			return p, errors.New("虚拟机内存超出资源上限")
		}
		out.MemoryMB = copyValue(*v)
	}
	if v := next.DiskGB; v != nil {
		switch view.State {
		case "starting", "configuring", "stopping":
			return p, errors.New("请等虚拟机开关机结束后再调整工作盘")
		}
		if *v < max(10, view.MinDiskGB) || *v > min(maxDiskGB, view.MaxDiskGB) {
			return p, errors.New("工作盘上限超出可用范围，需保留 5 GiB 空间")
		}
		out.DiskGB = copyValue(*v)
	}
	return out, nil
}
func copyValue[T any](v T) *T { return &v }

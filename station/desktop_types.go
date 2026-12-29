// Fields and JSON tags from compute-station 1.6.7 amd64. Private types
// are exported for the local guest adapter. See 电脑端/layouts.json.
package station

type VMResourcePatch struct {
	DesktopGeometry *string `json:"desktop_geometry,omitempty"`
	DesktopDPI      *string `json:"desktop_dpi,omitempty"`
	MemoryMB        *int    `json:"memory_mb,omitempty"`
	DiskGB          *int    `json:"disk_gb,omitempty"`
	IdleMinutes     *int    `json:"idle_minutes,omitempty"`
}

type VMResourceState struct {
	DesktopGeometry string `json:"desktop_geometry"`
	DesktopDPI      string `json:"desktop_dpi"`
	MemoryMB        int    `json:"memory_mb"`
	MaxMemoryMB     int    `json:"max_memory_mb"`
	RunningMemoryMB int    `json:"running_memory_mb"`
	CPUs            int    `json:"cpus"`
	Jobs            int    `json:"jobs"`
	DiskGB          int    `json:"disk_gb"`
	MinDiskGB       int    `json:"min_disk_gb"`
	MaxDiskGB       int    `json:"max_disk_gb"`
	UsedBytes       int64  `json:"used_bytes"`
	IdleMinutes     int    `json:"idle_minutes"`
	HasDisk         bool   `json:"has_disk"`
	CanClear        bool   `json:"can_clear"`
	DiskToken       string `json:"disk_token,omitempty"`
}

type VMConfigView struct {
	VMResourceState
	State          string `json:"state"`
	CanRestart     bool   `json:"can_restart"`
	ImageVersion   string `json:"image_version"`
	DesktopVersion string `json:"desktop_version"`
	DesktopState   string `json:"desktop_state"`
	QEMUVersion    string `json:"qemu_version"`
}

type VMFileRequest struct {
	ID    string `json:"id"`
	Path  string `json:"path,omitempty"`
	Guest string `json:"guest"`
	Yes   bool   `json:"yes,omitempty"`
}

type VMFileResult struct {
	Path    string `json:"path"`
	Bytes   int64  `json:"bytes"`
	Renamed bool   `json:"renamed,omitempty"`
}

// Wire fields recovered from the Go type descriptors of compute-station 1.6.7.
// NativeCommand is exported here so the offline adapter can use it.
package station

import "time"

type Settings struct {
	Tiers          []string `json:"tiers"`
	Paused         bool     `json:"paused"`
	Disconnected   bool     `json:"disconnected,omitempty"`
	UpdateDisabled bool     `json:"update_disabled,omitempty"`
	VMWebSharing   bool     `json:"vm_web_sharing,omitempty"`
	AllowTaskSleep bool     `json:"allow_task_sleep,omitempty"`
	MaxJobs        int      `json:"max_jobs,omitempty"`
	CPUPercent     int      `json:"cpu_percent,omitempty"`
	MemoryMB       int      `json:"memory_mb,omitempty"`
	FolderGB       int      `json:"folder_gb,omitempty"`
}

type Status struct {
	Paired    bool      `json:"paired"`
	Online    bool      `json:"online"`
	Account   string    `json:"account,omitempty"`
	Allowed   []string  `json:"allowed"`
	Mine      []string  `json:"mine"`
	Effective []string  `json:"effective"`
	Paused    bool      `json:"paused,omitempty"`
	Problem   string    `json:"problem,omitempty"`
	Since     time.Time `json:"since"`
}

type NativeCommand struct {
	Project    string   `json:"project,omitempty"`
	Argv       []string `json:"argv"`
	Env        []string `json:"env,omitempty"`
	TimeoutSec int      `json:"timeoutSec,omitempty"`
	Bg         bool     `json:"bg,omitempty"`
}

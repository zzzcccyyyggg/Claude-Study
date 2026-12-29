package station

import (
	"errors"
	"time"
	"wscompute/vmproto"
)

// Start maps only validated project names into guest paths. An empty Dir
// delegates the default working directory to the guest.
func (c NativeCommand) Start(id string) (vmproto.ExecStart, error) {
	q := vmproto.ExecStart{ID: id, Argv: c.Argv, Env: c.Env, TimeoutSec: c.TimeoutSec, Bg: c.Bg}
	if c.Project != "" {
		if !vmproto.ValidSyncProject(c.Project) {
			return vmproto.ExecStart{}, errors.New("项目名称无效")
		}
		q.Dir = "/home/dev/项目/" + c.Project
	}
	if err := q.Validate(); err != nil {
		return vmproto.ExecStart{}, err
	}
	return q, nil
}

// Limits applies the desktop defaults and bounds. Host observations are inputs
// so the reconstruction never needs to read a user's machine configuration.
func (s Settings) Limits(totalMB, cores int) Settings {
	if cores <= 0 {
		cores = 16
	}
	if s.MaxJobs == 0 {
		s.MaxJobs = 4
	}
	s.MaxJobs = min(max(1, s.MaxJobs), min(16, max(4, cores)))
	if s.CPUPercent == 0 {
		s.CPUPercent = 50
	}
	s.CPUPercent = min(100, max(10, s.CPUPercent))
	if s.FolderGB == 0 {
		s.FolderGB = 100
	}
	s.FolderGB = min(100000, max(1, s.FolderGB))
	capMB, defaultMB := 65536, 2048
	if totalMB > 0 {
		capMB = max(512, (totalMB-2048)/512*512)
		defaultMB = max(2048, totalMB/1024*512)
	}
	if s.MemoryMB == 0 {
		s.MemoryMB = defaultMB
	}
	s.MemoryMB = min(capMB, max(512, s.MemoryMB))
	return s
}

type Budget struct {
	Jobs, PerTaskCPUPercent, PerTaskMB int
}

// TaskBudget combines the separate taskLimits and maxJobs calculations.
func (s Settings) TaskBudget(totalMB, cores, reservedMB, perTaskCapMB int) Budget {
	s = s.Limits(totalMB, cores)
	n := s.MaxJobs
	remaining := s.MemoryMB - max(0, reservedMB)
	mem := max(0, remaining) / n
	if perTaskCapMB > 0 {
		mem = min(mem, perTaskCapMB)
	}
	result := Budget{n, max(1, s.CPUPercent/n), mem}
	if reservedMB > 0 && remaining/n < 512/n {
		result.Jobs = 0
	}
	return result
}

func IdleDuration(minutes *int) time.Duration {
	if minutes == nil {
		return 10 * time.Minute
	}
	return time.Duration(*minutes) * time.Minute
}

// Headline mirrors the order of the desktop settings page (app.js, headline).
// Virtual machine state is displayed separately. This function never contacts a gateway.
func (st Status) Headline(s Settings, switching, active bool, now time.Time) string {
	switch {
	case switching:
		return "正在连接新的服务器…"
	case s.Disconnected:
		return "已断开"
	case !st.Paired:
		return "还没有连接服务器"
	case !st.Online && st.Problem != "":
		return "没有连上服务器"
	case !st.Online:
		return "正在连接…"
	case s.Paused:
		return "已暂停"
	case active:
		return "正在为隔离区干活"
	case len(st.Effective) == 0 && !st.Since.IsZero() && now.Sub(st.Since) < 5*time.Second:
		return "刚连上，正在确认…"
	case len(st.Effective) == 0:
		return "已连上，但没有可以做的事"
	default:
		return "已连上，随时可以干活"
	}
}

package station

import (
	"slices"
	"time"
)

// ControlActivity is an explicit in-memory fixture for UI activity rows.
// No real job handles, OS operations or file contents are involved.
type ControlActivity struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	State string `json:"state"`
	Done  int64  `json:"done,omitempty"`
	Total int64  `json:"total,omitempty"`
}

func (ui *VMUI) dropNativeWork() {
	ui.Work = slices.DeleteFunc(slices.Clone(ui.Work), func(a ControlActivity) bool { return a.Kind == "native" })
}
func validControlTiers(tiers, supported []string) bool {
	for i, t := range tiers {
		if (t != "task" && t != "script" && t != "native") || slices.Contains(tiers[:i], t) || !slices.Contains(supported, t) {
			return false
		}
	}
	return true
}

// The page posts seven fields on every settings save. Its two optional
// switches are present only for the click that changed them.
func (ui *VMUI) control(now time.Time, path string, body []byte) VMUIReply {
	s, cfg, supported := ui.status()
	epoch := ui.connectionEpoch
	if path == "/api/connection" {
		var disconnected *bool
		if !uiObject(body, map[string]any{"disconnected": &disconnected}) || disconnected == nil {
			return uiError(400, "连接设置无效")
		}
		if !s.Paired {
			return uiError(409, "还没有连接服务器")
		}
		if cfg.Disconnected == *disconnected {
			return ui.state()
		}
		epoch++
		cfg.Disconnected = *disconnected
		// A reconnect request is pending until the next explicit server event.
		s.Online = false
		s.Since = now
		s.Problem = ""
		s.Allowed = []string{}
		s.Effective = []string{}
	} else {
		fields := map[string]any{"tiers": &cfg.Tiers, "paused": &cfg.Paused, "update_disabled": &cfg.UpdateDisabled,
			"max_jobs": &cfg.MaxJobs, "cpu_percent": &cfg.CPUPercent, "memory_mb": &cfg.MemoryMB, "folder_gb": &cfg.FolderGB,
			"vm_web_sharing": &cfg.VMWebSharing, "allow_task_sleep": &cfg.AllowTaskSleep}
		if !uiObject(body, fields) {
			return uiError(400, "设置参数无效")
		}
		delete(fields, "vm_web_sharing")
		delete(fields, "allow_task_sleep")
		if len(fields) != 0 || !validControlTiers(cfg.Tiers, supported) {
			return uiError(400, "设置不完整或包含不可用的档位")
		}
		h := ui.Power.profile.Host
		limits := cfg.Limits(h.MemoryMB, h.CPUCount)
		if cfg.FolderGB != limits.FolderGB {
			return uiError(400, "上限要填 1 到 100000 之间的整数")
		}
		if cfg.CPUPercent != limits.CPUPercent || cfg.MaxJobs != limits.MaxJobs || cfg.MemoryMB != limits.MemoryMB {
			return uiError(400, "资源上限超出范围")
		}
		s.Paused = cfg.Paused
	}
	return ui.commitControl(s, cfg, epoch)
}

// The epoch belongs to the fixture, not the JSON wire protocol. Never let a
// late response from the previous connection restore a withdrawn permission.
func (ui *VMUI) ConnectionEpoch() uint64 { return ui.connectionEpoch }
func (ui *VMUI) ConfirmConnection(now time.Time, epoch uint64, allowed []string) VMUIReply {
	if ui.Power == nil {
		return uiError(503, "算力站没有响应")
	}
	s, cfg, _ := ui.status()
	if epoch != ui.connectionEpoch || cfg.Disconnected || !s.Paired {
		return uiError(409, "连接已变化")
	}
	if !validControlTiers(allowed, []string{"task", "script", "native"}) {
		return uiError(400, "服务器档位无效")
	}
	if !s.Online {
		s.Since = now
	}
	s.Online = true
	s.Problem = ""
	s.Allowed = append([]string{}, allowed...)
	return ui.commitControl(s, cfg, epoch)
}
func (ui *VMUI) commitControl(s Status, cfg Settings, epoch uint64) VMUIReply {
	// Stage changes on copies, including cancellation of an in-flight boot.
	// Preserve the caller's Power pointer and publish only a complete snapshot.
	next, p := *ui, *ui.Power
	next.Power = &p
	p.limits = cfg
	next.Status = s
	next.connectionEpoch = epoch
	next.Status, _, _ = next.status()
	active := next.Status.Effective
	next.Work = slices.DeleteFunc(slices.Clone(ui.Work), func(a ControlActivity) bool {
		if len(active) == 0 {
			return true
		}
		switch a.Kind {
		case "task", "script", "native":
			return !slices.Contains(active, a.Kind)
		}
		return false
	})
	h := p.profile.Host
	if !slices.Contains(active, "native") || p.ReservedMB() > cfg.Limits(h.MemoryMB, h.CPUCount).MemoryMB {
		if p.State() != "off" && p.State() != "error" {
			if _, e := p.Stop(GuestActivity{}); e != nil {
				return uiError(409, e.Error())
			}
		}
		next.Activity = GuestActivity{}
		next.dropNativeWork()
	}
	result := next.state()
	if result.Status == 200 {
		*ui.Power = p
		next.Power = ui.Power
		*ui = next
	}
	return result
}

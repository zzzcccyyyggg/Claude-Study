package station

import (
	"context"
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
	return ui.controlContext(context.Background(), now, path, body)
}

func (ui *VMUI) controlContext(ctx context.Context, now time.Time, path string, body []byte) VMUIReply {
	s, cfg, supported := ui.status()
	epoch := ui.connectionEpoch
	if path == "/api/connection" {
		var disconnected *bool
		if !uiObject(body, map[string]any{"disconnected": &disconnected}) || disconnected == nil {
			return uiError(400, "连接设置无效")
		}
		next, status, err := cfg.SetConnection(*disconnected, s, now)
		if err != nil {
			return uiError(409, err.Error())
		}
		if cfg.Disconnected == next.Disconnected {
			return ui.state()
		}
		epoch++
		cfg, s = next, status
	} else {
		next, err := cfg.SavePreferences(body, ui.Power.profile.Host, supported)
		if err != nil {
			return uiError(400, err.Error())
		}
		cfg = next
		s.Paused = cfg.Paused
	}
	return ui.commitControlContext(ctx, s, cfg, epoch)
}

// The epoch belongs to the fixture, not the JSON wire protocol. Never let a
// late response from the previous connection restore a withdrawn permission.
func (ui *VMUI) ConnectionEpoch() uint64 { return ui.connectionEpoch }
func (ui *VMUI) ConfirmConnection(now time.Time, epoch uint64, allowed []string) VMUIReply {
	return ui.ConfirmConnectionContext(context.Background(), now, epoch, allowed)
}

func (ui *VMUI) ConfirmConnectionContext(ctx context.Context, now time.Time, epoch uint64, allowed []string) VMUIReply {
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
	return ui.commitControlContext(ctx, s, cfg, epoch)
}
func (ui *VMUI) commitControl(s Status, cfg Settings, epoch uint64) VMUIReply {
	return ui.commitControlContext(context.Background(), s, cfg, epoch)
}

func (ui *VMUI) commitControlContext(ctx context.Context, s Status, cfg Settings, epoch uint64) VMUIReply {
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
			if _, e := p.StopContext(ctx, GuestActivity{}); e != nil {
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

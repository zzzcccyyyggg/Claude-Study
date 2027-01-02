package station

import (
	"errors"
	"time"
	"wscompute/proto"
)

// ManualAccess is the observed owner connection and negotiated capability.
// Power also validates the local tier, pause flag, region and available memory.
type ManualAccess struct{ Online, Disconnected, NativeEffective bool }

type manualTransition struct {
	action       string
	memory, cpus int
	region       proto.WorkspaceRegion
}

// NeedsVMConfirmation represents the original UI's HTTP 409 plus
// X-VM-Confirm: required. A regular busy error is not a confirmation request.
func NeedsVMConfirmation(err error) bool {
	var e *PowerError
	return errors.As(err, &e) && e.Code == "confirm"
}

func (v VMConfigView) MemoryPending() bool {
	return v.State == "running" && v.RunningMemoryMB > 0 && v.RunningMemoryMB != v.MemoryMB
}

// BeginManual checks the current usage, not the last UI poll. A later stop
// can supersede a start. Return values are local epochs, never remote job IDs.
// The owner serializes these calls like all other Power operations.
func (p *Power) BeginManual(now time.Time, action string, confirm bool, access ManualAccess, a GuestActivity) (uint64, error) {
	switch action {
	case "start", "restart", "stop":
	default:
		return 0, &PowerError{"badrequest", "未知开关机操作"}
	}
	if p.state == "stopping" || p.manual != nil && action != "stop" {
		return 0, &PowerError{"busy", "虚拟机正在切换状态"}
	}
	if action == "start" && p.state != "off" && p.state != "error" {
		return 0, &PowerError{"busy", "虚拟机已启动或正在开机"}
	}
	if action == "restart" && p.state != "running" {
		return 0, &PowerError{"vm_off", "仅运行中的虚拟机可重启"}
	}
	if action == "stop" && p.state != "running" && p.state != "starting" && p.state != "configuring" {
		return 0, &PowerError{"vm_off", "虚拟机没有开机"}
	}
	if !confirm && (action == "restart" || action == "stop" && a.busy()) {
		return 0, &PowerError{"confirm", "任务、文件传输或网页连接会中断，请确认后继续"}
	}
	tx := &manualTransition{action: action}
	if action != "stop" {
		if !access.Online || access.Disconnected || p.limits.Disconnected || !access.NativeEffective {
			return 0, &PowerError{"disabled", "需要连接服务器并启用③"}
		}
		// A failed boot may be retried by the owner. Plan on a copy so a failed
		// restart check never takes down the running guest or changes its budget.
		plan := *p
		// Planning is local-only. The real lifecycle is invoked once by
		// ManualContext after the transaction has an epoch.
		plan.lifecycle = nil
		plan.target = VMTarget{}
		plan.state = "off"
		if _, e := plan.Ensure(now); e != nil {
			return 0, e
		}
		tx.memory, tx.cpus, tx.region = plan.allocationMB, plan.cpus, plan.applied
	}
	p.manualSeq++
	p.manual = tx
	if action == "start" {
		p.state = "starting"
		p.allocationMB, p.cpus = tx.memory, tx.cpus
	} else {
		p.state = "stopping"
	}
	return p.manualSeq, nil
}

// AdvanceManual consumes one local completion event. The boolean indicates
// completion of this request. Stale events never mutate the current state.
// On revocation the owner can stop the guest or pass a failure at completion.
func (p *Power) AdvanceManual(now time.Time, seq uint64, failure error) (bool, error) {
	tx := p.manual
	if tx == nil || seq != p.manualSeq {
		return true, &PowerError{"stale", "开关机请求已被替代"}
	}
	if failure != nil {
		p.manual = nil
		// A failed stop or the first part of a failed restart never
		// proves the previous guest is gone. Keep its charge until an
		// observation or a successful stop resolves the transition.
		if p.state == "stopping" && p.ReservedMB() != 0 {
			return true, failure
		}
		p.state = "error"
		p.allocationMB, p.cpus = 0, 0
		p.applied = proto.WorkspaceRegion{}
		return true, failure
	}
	switch p.state {
	case "stopping":
		p.applied = proto.WorkspaceRegion{}
		p.allocationMB, p.cpus = 0, 0
		if tx.action == "stop" {
			p.manual = nil
			p.state = "off"
			return true, nil
		}
		p.state = "starting"
		p.allocationMB, p.cpus = tx.memory, tx.cpus
	case "starting":
		p.state = "configuring"
	case "configuring":
		p.bootSeq++
		p.applied = tx.region
		p.Touch(now)
		p.manual = nil
		p.state = "running"
		return true, nil
	default:
		return true, &PowerError{"stale", "虚拟机状态已变化"}
	}
	return false, nil
}

// Manual is the deterministic synchronous path used by an offline fixture.
// For cancellation or failure injection use BeginManual and AdvanceManual.
func (p *Power) Manual(now time.Time, action string, confirm bool, access ManualAccess, a GuestActivity) ([]string, error) {
	seq, e := p.BeginManual(now, action, confirm, access, a)
	if e != nil {
		return nil, e
	}
	states := []string{p.State()}
	for {
		done, e := p.AdvanceManual(now, seq, nil)
		if e != nil {
			return states, e
		}
		states = append(states, p.State())
		if done {
			return states, nil
		}
	}
}

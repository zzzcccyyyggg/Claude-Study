package main

import (
	"reflect"
	"wscompute/workspace"
)

// A control request belongs to the communication area, even if it has
// never started. The bridge keeps the last consumed sequence separately.
type pendingMode struct {
	mode string
	seq  int64
}

func (z *zoneSession) requestedMode(id string) pendingMode {
	if r := z.routes[id]; r != nil {
		return pendingMode{r.controlMode, r.controlSeq}
	}
	return z.unboundModes[id]
}

func (z *zoneSession) storeMode(id, mode string, seq int64) {
	if r := z.routes[id]; r != nil {
		r.controlMode, r.controlSeq = mode, seq
		return
	}
	if z.unboundModes == nil {
		z.unboundModes = make(map[string]pendingMode)
	}
	z.unboundModes[id] = pendingMode{mode, seq}
}

func (z *zoneSession) requestMode(id, mode string) row {
	rec, ok := z.manager.Get(id)
	if !ok || rec.State == "destroyed" {
		return adminFailure(7, "状态", "编号不存在")
	}
	if rec.Role != workspace.Comm {
		return adminFailure(3, "微信桥模式", "只有通讯区有微信桥")
	}
	seq := z.now.UnixMilli()
	if _, err := workspace.NativeMode(mode, seq); err != nil {
		return adminFailure(6, "微信桥模式", "没能写给微信桥")
	}
	if z.hasModeTree() && z.homes.modes.Request(id, mode, seq) != nil {
		return adminFailure(6, "微信桥模式", "没能写给微信桥")
	}
	z.storeMode(id, mode, seq)
	return row{"action": "admin", "ok": true, "data": row{"id": id, "mode": mode}}
}

func (z *zoneSession) applyControlMode(fault string) string {
	if z.hasModeTree() || z.modeRead != nil {
		return z.applyModeFile(fault)
	}
	if z.controlMode == "" {
		return "absent"
	}
	return z.wechat.ApplyModeRequest(z.controlMode, uint64(z.controlSeq), fault)
}

func (z *zoneSession) pollControlMode(fault string) string {
	rec, ok := z.manager.Get(z.comm)
	if !ok || rec.State != "running" || !z.manager.BridgeEnabled(z.comm) || z.orcaRuntime.Down(z.comm) {
		return "off"
	}
	if z.connectionIdle() {
		return "idle"
	}
	if !z.yield.Blocked() && z.now.Before(z.loop.retryAt) {
		return "backoff"
	}
	return z.applyControlMode(fault)
}

func (z *zoneSession) modeStatus(id string) row {
	req := z.requestedMode(id)
	pending := req.mode != ""
	var mode string
	var applied uint64
	var have bool
	if r := z.routes[id]; r != nil {
		state := r.wechat.SavedMode()
		mode = "auto"
		if state.Manual {
			mode = "manual"
		}
		applied, have = state.Sequence, state.HaveSequence
		pending = pending && r.wechat.PendingMode(uint64(req.seq))
	}
	return row{"action": "mode-status", "comm": id, "mode": mode, "requested": req.mode, "sequence": req.seq, "applied": applied, "have_applied": have, "pending": pending}
}

func isPauseStatus(args []string) bool {
	status := false
	for _, arg := range args {
		if arg == "--here" {
			continue
		}
		if status || arg != "status" {
			return false
		}
		status = true
	}
	return status
}

func (z *zoneSession) modeEvent(q zoneInput) (row, error) {
	if q.Op == "mode-status" && reflect.DeepEqual(q, zoneInput{Op: q.Op, ID: q.ID}) {
		id := q.ID
		if id == "" {
			id = z.comm
		}
		if rec, ok := z.manager.Get(id); ok && rec.Role == workspace.Comm && rec.State != "destroyed" {
			return z.modeStatus(id), nil
		}
		return nil, errNoTurn
	}
	if z.wechat == nil {
		return nil, errNoTurn
	}
	switch q.Op {
	case "mode-poll":
		if !reflect.DeepEqual(q, zoneInput{Op: q.Op, Mode: q.Mode}) || q.Mode != "" && q.Mode != "pause-error" && q.Mode != "sequence-error" {
			return nil, errNoTurn
		}
		result := z.pollControlMode(q.Mode)
		r := z.modeStatus(z.comm)
		r["action"], r["result"] = q.Op, result
		return r, nil
	case "bridge-pause":
		if !reflect.DeepEqual(q, zoneInput{Op: q.Op, Params: q.Params, Answer: q.Answer}) || len(q.Params) > 32 || len(q.Answer) > 256 {
			return nil, errNoTurn
		}
		for _, a := range q.Params {
			if len(a) > 128 {
				return nil, errNoTurn
			}
		}
		result, err := z.desktopPause(q)
		if err != nil {
			return nil, err
		}
		return row{"action": q.Op, "code": result.Code, "text": result.Text, "mode": result.Mode, "changed": result.Changed}, nil
	}
	return nil, errNoTurn
}

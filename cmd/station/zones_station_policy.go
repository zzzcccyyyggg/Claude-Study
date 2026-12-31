package main

import (
	"errors"
	"slices"
	"strconv"
	"wscompute/workspace"
)

// Preserve the original order: workspace, installation, request, then slot.
// A rejected request must not touch a route or its existing work.
func (z *zoneSession) computePreflight(cmd workspace.Command, raw []byte) row {
	const step = "本地算力站"
	switch cmd.Option {
	case "register-key":
		// The service checks the request before looking up the workspace.
		// A valid but unavailable target gets a gateway acknowledgement.
		if !z.legacyV31 && workspace.ValidateStationRegistration(raw) != nil {
			return adminFailure(2, "参数校验", "请求不合法")
		}
		return nil
	case "stations", "set", "renew", "remove", "status":
	case "pair-file", "revoke-pair":
		if z.legacyV30 {
			return nil
		}
	default:
		return nil
	}
	rec, ok := z.manager.Get(cmd.ID)
	if !ok {
		return adminFailure(7, "状态", "编号不存在")
	}
	if rec.Role == workspace.Comm {
		return adminFailure(3, step, "通讯区没有本地算力站")
	}
	if rec.State == "destroying" || rec.State == "destroyed" {
		return adminFailure(3, step, "这一套已经拆除或正在拆除")
	}
	// Reading and retiring an inventory must still be possible after a downgrade.
	if cmd.Option != "remove" && cmd.Option != "status" && cmd.Option != "revoke-pair" {
		cfg, err := z.manager.ComputeStatus(cmd.ID)
		if err == nil && !cfg.Enabled {
			msg, _ := (workspace.ComputeFeatures{Valid: cfg.Valid}).Describe()
			return adminFailure(3, step, msg)
		}
	}
	return nil
}

// A replacement starts offline. Keep host-wide readings and limits, while
// retiring only the predecessor's observations and live channels.
func (z *zoneSession) replaceStation(id string, slot int) {
	if slot < 1 || slot > 3 {
		return
	}
	if q, ok := z.telemetry[id]; ok {
		q.Slots = slices.DeleteFunc(q.Slots, func(v workspace.TelemetryObservation) bool { return v.Slot == slot })
		z.telemetry[id] = q
	}
	z.releaseStation(id, slot)
}

func (z *zoneSession) releaseStation(id string, slot int) {
	z.stationDisconnected(id, slot)
	for _, route := range z.routes {
		if route.work == id {
			for n, s := range route.slots {
				if slot == 0 || slot == n {
					s.close()
					delete(route.slots, n)
				}
			}
		}
	}
}

func (z *zoneSession) computeFailure(cmd workspace.Command, raw []byte, err error) row {
	const step = "本地算力站"
	if errors.Is(err, workspace.ErrInvalid) {
		var usage *workspace.UsageError
		if cmd.Option == "pair-file" && errors.As(err, &usage) {
			return adminFailure(usage.Code, usage.Step, usage.Message)
		}
		if cmd.Option == "stations" {
			var u *workspace.UsageError
			if errors.As(workspace.StationPatchError(raw), &u) {
				return adminFailure(u.Code, u.Step, u.Message)
			}
		}
		return adminFailure(2, "参数校验", "请求不合法")
	}
	if !errors.Is(err, workspace.ErrDenied) {
		return nil
	}
	switch cmd.Option {
	case "pair-file":
		if cfg, e := z.manager.ComputeStatus(cmd.ID); e == nil && cfg.Enabled {
			return adminFailure(3, step, "这台服务器每套最多配 "+strconv.Itoa(cfg.MaxStations)+" 台算力站")
		}
	case "renew":
		if n, _, e := workspace.ParseRenewal(raw); e == nil {
			return adminFailure(3, step, strconv.Itoa(n)+" 号还没有配对的电脑")
		}
	case "set":
		cfg, e := z.manager.ComputeStatus(cmd.ID)
		tiers, valid := workspace.ParseComputeTiers(raw)
		if e == nil && valid == nil {
			for _, tier := range tiers {
				if !slices.Contains(cfg.Server, tier) {
					return adminFailure(3, step, "超过这台服务器安装时选的上限")
				}
			}
			if len(tiers) > 0 && !slices.Contains(tiers, "task") {
				return adminFailure(3, step, "开算力站就必须开固定任务")
			}
		}
	}
	return nil
}

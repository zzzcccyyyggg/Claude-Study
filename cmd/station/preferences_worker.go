package main

import (
	"context"
	"errors"
	"slices"
	"time"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
)

// These controls belong only to an explicitly observed station fixture.
const ownerSettingsMessage = gate.LocalPreferenceMessage
const ownerSettingsCapability = gate.LocalPreferenceCapability

func ownerLimits(cfg *station.Settings, server grants) grants {
	if cfg == nil {
		return server
	}
	open := !cfg.Paused && !cfg.Disconnected
	server.task = server.task && open && slices.Contains(cfg.Tiers, "task")
	server.script = server.script && open && slices.Contains(cfg.Tiers, "script")
	server.native = server.native && open && slices.Contains(cfg.Tiers, "native")
	return server
}

func projectOwnerStatus(cfg *station.Settings, st *proto.StationStatus) {
	if cfg == nil {
		return
	}
	st.Paused = cfg.Paused || cfg.Disconnected
	if slices.Contains(st.Tiers, "native") {
		sharing := cfg.VMWebSharing
		st.VMWebSharing = &sharing
	}
	st.Tiers = slices.DeleteFunc(st.Tiers, func(t string) bool { return !slices.Contains(cfg.Tiers, t) })
	st.Workload.MaxJobs, st.Workload.CPUPercent, st.Workload.MemoryMB = cfg.MaxJobs, cfg.CPUPercent, cfg.MemoryMB
	st.LimitMB = int64(cfg.FolderGB) * 1024
}

func ownerGuestPolicy(ctx context.Context, guest *nativeLink, m proto.Msg, p proto.Policy, g grants, cfg *station.Settings, changed <-chan struct{}, stopForMemory bool) error {
	if !g.native || stopForMemory {
		guest.mu.Lock()
		guest.cancelLocked()
		guest.mu.Unlock()
	}
	if cfg != nil {
		p.Allowed = nil
		if g.task {
			p.Allowed = append(p.Allowed, "task")
		}
		if g.script {
			p.Allowed = append(p.Allowed, "script")
		}
		if g.native {
			p.Allowed = append(p.Allowed, "native")
		}
		msg, e := proto.NewMsg("policy", 0, p)
		if e != nil {
			return e
		}
		m = msg
	}
	if err := guest.applyPolicy(m); err != nil || guest.fixture == nil || g.native && !stopForMemory {
		return err
	}
	// An acknowledgement from the guest means shutdown was requested.
	// Wait for its actual off observation before acknowledging the owner.
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		guest.mu.Lock()
		off := guest.state.VMState == "off"
		guest.mu.Unlock()
		if off {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		case <-guest.session.Done():
			return errors.New("local guest closed")
		case <-timer.C:
			return errors.New("no local guest shutdown observation")
		}
	}
}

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

// These controls exist only on an explicitly observed station fixture.
// Neither message is a client RPC or part of the recovered VM protocol.
const ownerSettingsMessage = gate.LocalPreferenceMessage
const ownerSettingsCapability = gate.LocalPreferenceCapability
const ownerGuestPause = "fixture.owner.pause"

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

func ownerGuestPolicy(ctx context.Context, guest *nativeLink, m proto.Msg, p proto.Policy, g grants, cfg *station.Settings, changed <-chan struct{}) error {
	if !g.native {
		guest.mu.Lock()
		guest.cancelLocked()
		guest.mu.Unlock()
	}
	if cfg == nil {
		return guest.applyPolicy(m)
	}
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
	kind := "policy"
	if m.T == ownerSettingsMessage && (cfg.Paused || cfg.Disconnected || !slices.Contains(cfg.Tiers, "native")) && !g.native && guest.policyApplied != nil {
		kind = ownerGuestPause
	}
	msg, e := proto.NewMsg(kind, 0, p)
	if e != nil {
		return e
	}
	if e = guest.applyPolicy(msg); e != nil || kind != ownerGuestPause {
		return e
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

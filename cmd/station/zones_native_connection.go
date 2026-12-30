package main

import (
	"encoding/json"

	"wscompute/orca"
)

// Keep the declarative part of the configuration that passed Connect.
// Expanding it to a table of effective paths would change inheritance on
// the second private slot and groups. Never persist a later, unapplied poll.
type nativeTargetSettings struct {
	Worktree      string          `json:"worktree,omitempty"`
	Targets       json.RawMessage `json:"targets,omitempty"`
	DefaultTarget string          `json:"defaultTarget,omitempty"`
}

func (s nativeTargetSettings) configured() bool {
	return s.Worktree != "" || s.Targets != nil || s.DefaultTarget != ""
}

func (x *bridgeConnectionState) rememberTargets() {
	var cfg map[string]json.RawMessage
	_ = json.Unmarshal(x.sample.Config, &cfg)
	// This exact presence check is also used to verify old backups.
	x.customTargets = cfg["targets"] != nil || cfg["worktree"] != nil
	x.applied = nativeTargetSettings{}
	if !x.active.Ready {
		return
	}
	_ = json.Unmarshal(cfg["worktree"], &x.applied.Worktree)
	if table := cfg["targets"]; table != nil && string(table) != "null" {
		x.applied.Targets = table
	}
	var agent string
	if json.Unmarshal(cfg["defaultTarget"], &agent) == nil && (agent == "claude" || agent == "codex") {
		x.applied.DefaultTarget = agent
	}
}

// Reuse runtime validation with the destination's workspace, user and slots.
// The probe verifies configuration only. The manager separately gates live
// access, even if the saved route belongs to a stopped allocation.
func (z *zoneSession) restoreNativeConfig(data []byte, cfg bridgeConfig) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return errNative
	}
	for k := range fields {
		switch k {
		case "quote", "contact", "outAuto", "targets", "worktree", "defaultTarget":
		default:
			return errNative
		}
	}
	if fields["worktree"] == nil && fields["targets"] == nil && fields["defaultTarget"] == nil {
		return nil
	}
	sample := &bridgeConnectionInput{Config: data}
	if !z.validConnection(sample) || cfg.DefaultTarget != "" && cfg.DefaultTarget != "claude" && cfg.DefaultTarget != "codex" {
		return errNative
	}
	z.observeConnection(sample)
	v := z.probeConnection(true)
	if !v.Ready || v.ContactsBad {
		return errNative
	}
	z.setConnection(v)
	return nil
}

// A saved submission pins the same session even if the imported worker has
// not opened a new pane yet. The selector is data, never a filesystem path.
func (z *zoneSession) nativeTerminal(t *zoneTurn) (terminalTree, error) {
	var selector string
	var err error
	if x := z.loop.connection; x != nil {
		selector, err = x.active.Targets.Select(t.agent, t.thread)
	} else {
		w, ok := z.manager.Get(z.work)
		if !ok {
			return terminalTree{}, errNative
		}
		selector, err = orca.ResolveWorktree(z.work, "/home/"+w.User, "")
	}
	if err != nil {
		return terminalTree{}, errNative
	}
	return terminalTree{t.agent, t.thread, selector}, nil
}

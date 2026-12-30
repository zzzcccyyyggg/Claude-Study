package main

import (
	"wscompute/orca"
	"wscompute/wxbridge"
)

// The peer must still own this particular binding. A group and a private
// contact can both use the same agent without sharing a terminal.
func (z *zoneSession) terminal(peer, thread, agent string) orca.TerminalStatus {
	status := z.fixture.Terminal(&z.backend, z.queue, z.work, thread, agent)
	if status.Session == "" || z.terminalOwners[status.Session] != peer {
		return orca.TerminalStatus{State: "down"}
	}
	return status
}

func terminalLabel(state string) string {
	switch state {
	case "idle":
		return "空闲"
	case "busy":
		return "忙"
	case "down":
		return "未运行"
	default:
		return "不知道（后端不可用）"
	}
}

// Faults are observations of exactly one command. A failed stop still
// clears queued work. Never persist a fault on the next turn's binding.
func (z *zoneSession) terminalCommand(r wxbridge.Result, id, mode string) row {
	if z.legacyWorkflow || (r.Action != "command" && r.Action != "reply") ||
		!(r.Command == "list" && mode == "probe-failed" || r.Command == "stop" && mode == "interrupt-failed") {
		return z.receive(r, id)
	}
	z.dispatch.lastIn = z.now
	var prior []row
	for _, item := range r.Before {
		prior = append(prior, z.accept(item, ""))
	}
	out := z.dispatchObserved(r, row{"peer": r.Peer, "agent": r.Agent, "thread": r.Thread}, mode)
	z.queueDirectReply(r, out)
	if len(prior) > 0 {
		out["before"] = prior
	}
	return out
}

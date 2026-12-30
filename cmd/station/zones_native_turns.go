package main

import (
	"bytes"

	"wscompute/wxbridge"
)

// Native turns use the local agent name. Resolve it through the current
// stable slot, never through roster order or a thread from the input.
func (z *zoneSession) turnTargets(peer string) map[string]string {
	targets := make(map[string]string)
	for _, target := range z.wechat.DispatchTargets(peer) {
		targets[target.Agent] = target.Thread
	}
	return targets
}

func (z *zoneSession) exportNativeTurns(tree wxbridge.BridgeTree) error {
	sent := make(map[string]bool)
	for _, req := range z.queue.Pending() {
		if state, ok := z.queue.Progress(req.ID); ok && state.Phase == "sent" {
			t := z.turns[req.ID]
			if t == nil {
				return errNative
			}
			sent[t.peer] = true
		}
	}
	for _, p := range z.wechat.PeerSlots() {
		raw, err := z.activity.ExportTurns(p.Name, z.turnTargets(p.Name))
		if err != nil {
			return errNative
		}
		// Preserve an explicit empty ledger for a sent request: absence
		// selects the legacy fallback based on sentAt during import.
		if sent[p.Name] || !bytes.Equal(bytes.TrimSpace(raw), []byte("[]")) {
			tree[peerPath(p, "turns.json")] = raw
		}
	}
	return nil
}

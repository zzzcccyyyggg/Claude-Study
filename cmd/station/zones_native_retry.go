package main

import (
	"encoding/json"
	"time"

	"wscompute/orca"
	"wscompute/station"
	"wscompute/wxbridge"
)

// agents.json is scoped to one original peer slot. Its entries are
// observations only. Never use one to select or provision a live terminal.
type nativeAgent struct {
	Handle    string      `json:"handle"`
	CreatedAt json.Number `json:"createdAt,omitempty"`
	LastTry   json.Number `json:"lastTry,omitempty"`
	Replace   bool        `json:"replace,omitempty"`
}

func (z *zoneSession) readNativeAgents(tree wxbridge.BridgeTree, peers []wxbridge.PeerSlot) (map[string]nativeAgent, error) {
	agents := map[string]nativeAgent{}
	handles := map[string]bool{}
	for _, p := range peers {
		raw, present := tree[peerPath(p, "agents.json")]
		if !present {
			continue
		}
		var entries map[string]nativeAgent
		if z.legacyV35 || station.DecodeStrict(raw, &entries) != nil || entries == nil {
			return nil, errNative
		}
		for _, target := range z.wechat.DispatchTargets(p.Name) {
			a, ok := entries[target.Agent]
			if !ok {
				continue
			}
			delete(entries, target.Agent)
			for _, stamp := range []json.Number{a.CreatedAt, a.LastTry} {
				when, valid := wxbridge.NativeTime(stamp)
				if !valid || when.After(z.now) {
					return nil, errNative
				}
			}
			if a.Handle == "" {
				continue
			}
			if a.Replace || handles[a.Handle] || !orca.ValidSavedHandle(a.Handle) {
				return nil, errNative
			}
			handles[a.Handle] = true
			agents[target.Thread] = a
		}
		if len(entries) != 0 {
			return nil, errNative
		}
	}
	return agents, nil
}

// Offline exports additionally bind the spelling of the peer and member,
// the original question and the saved handle to this queue item. The
// checksum detects drift. It never replaces the independent route checks.
func nativeRetryBinding(t *zoneTurn, item nativeRequest, pin terminalTree, handle string) string {
	return digestFile(nativeJSON([]string{string(nativeJSON(item)), handle, t.work, t.peer, t.member,
		pin.agent, pin.thread, pin.engine, pin.selector}))
}

func (z *zoneSession) restoreNativeRetry(t *zoneTurn, item nativeRequest, links nativeLinks, indexed bool, agent nativeAgent, at, seen time.Time) error {
	if z.legacyV35 || z.cli != nil || agent.Handle == "" || item.Retry == nil || at.After(z.now) ||
		!seen.IsZero() && seen.After(at) {
		return errNative
	}
	pin, err := z.nativeTerminal(t)
	if err != nil || indexed && (links.Worktree != pin.selector || links.Engine != pin.engine ||
		links.Retry != nativeRetryBinding(t, item, pin, agent.Handle)) {
		return errNative
	}
	saved := orca.SavedRetry{Handle: agent.Handle, RequestID: *item.Retry}
	z.backend.SetLegacySubmittedText(false)
	if t.terminal.SetChatEngine(pin.engine) != nil ||
		z.backend.RestoreRetry(z.queue, &z.fixture, t.id, &t.terminal, saved) != nil {
		return errNative
	}
	z.pinNativePane(t, pin)
	t.retryAgent = &agent
	return nil
}

func (z *zoneSession) pinNativePane(t *zoneTurn, pin terminalTree) {
	if z.terminalTrees == nil {
		z.terminalTrees = make(map[string]terminalTree)
	}
	if z.terminalOwners == nil {
		z.terminalOwners = map[string]string{}
	}
	z.terminalTrees[t.session] = pin
	z.terminalOwners[t.session] = t.peer
	t.synthetic = true
}

func (z *zoneSession) nativeRetryReady(t *zoneTurn, retry string) (terminalTree, bool) {
	if z.legacyV35 || z.cli != nil || t.retryAgent == nil || !t.synthetic || t.manualBackend || t.viaCLI ||
		z.terminalOwners[t.session] != t.peer {
		return terminalTree{}, false
	}
	saved, ok := t.terminal.SavedRetry()
	if !ok || saved.Handle != t.retryAgent.Handle || saved.RequestID != retry || z.backend.OwnedHandle(t.session) != saved.Handle {
		return terminalTree{}, false
	}
	pin, err := z.nativeTerminal(t)
	return pin, err == nil && z.terminalTrees[t.session] == pin
}

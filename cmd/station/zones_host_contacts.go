package main

import (
	"encoding/json"
	"slices"

	"wscompute/workspace"
)

// A failed write leaves the installed control file at its previous value.
// Keep this separate from the administrator's unfiltered contact records.
func (z *zoneSession) hostControlJSON(id string) ([]byte, error) {
	if text, pending := z.hostContacts[id]; pending {
		return []byte(text), nil
	}
	if z.legacyV33 {
		return z.manager.ControlJSON(id)
	}
	return z.manager.InstalledControlJSON(id)
}

func (z *zoneSession) hostContactsPending() bool { return len(z.hostContacts) != 0 }

// Capture the old file before applying the new installation profile. Some
// communication areas have never been selected and have no active bridge.
func (z *zoneSession) captureHostContacts() {
	files := make(map[string]string)
	for _, c := range z.manager.List() {
		if c.Role != workspace.Comm || c.State == "destroyed" || c.State == "destroying" {
			continue
		}
		if r := z.routes[c.ID]; r != nil {
			files[c.ID] = r.roster
		} else if raw, err := z.hostControlJSON(c.ID); err == nil {
			files[c.ID] = string(raw)
		}
	}
	z.hostContacts = files
}

// Refresh just the contacts file. In particular this is not a full control
// sync, so it cannot repair a pending component switch or a mode request.
func (z *zoneSession) refreshHostContacts(failed []string) int {
	original := z.zoneRoute
	defer func() {
		z.zoneRoute = original
		z.refreshBindings()
	}()
	changed := 0
	for _, c := range z.manager.List() {
		id := c.ID
		if c.Role != workspace.Comm || c.State == "destroyed" || c.State == "destroying" {
			continue
		}
		old, known := z.hostContacts[id]
		r := z.routes[id]
		if r != nil {
			old, known = r.roster, true
		}
		raw, err := z.manager.InstalledControlJSON(id)
		if err != nil || !known {
			continue
		}
		if old == string(raw) {
			if r != nil {
				r.wechat.HoldChannels(false, false)
			}
			delete(z.hostContacts, id)
			continue
		}
		if r != nil {
			f := z.manager.HostProfile()
			r.wechat.HoldChannels(!f.Private, !f.Group)
		}
		if slices.Contains(failed, id) {
			continue
		}
		if r != nil {
			z.zoneRoute = r
			if !z.installHostRoster(c, raw) {
				continue
			}
		}
		delete(z.hostContacts, id)
		changed++
	}
	return changed
}

func (z *zoneSession) installHostRoster(c workspace.Record, raw []byte) bool {
	var prev, next workspace.Record
	old := z.chatRoutes()
	if json.Unmarshal([]byte(z.roster), &prev) != nil || json.Unmarshal(raw, &next) != nil || z.reloadRoster(raw) != nil {
		return false
	}
	prev, next = old.Project(prev), z.chatRoutes().Project(next)
	l := &z.loop
	if l.told == nil && !l.restart && c.State == "running" && z.manager.BridgeEnabled(c.ID) {
		// A running bridge may not have received a synthetic tick yet.
		// Its first 30-second comparison still starts with the old file.
		l.cycle.Start(z.now)
		l.told = map[string]string{}
		l.roster = z.roster
	}
	z.roster = string(raw)
	if x := l.connection; x != nil {
		z.wechat.SetConnection(x.active)
	}
	// control contains the contact lists only. Keep the verified
	// endpoints for pending notices bound to both workspaces.
	next.ID, next.Target = c.ID, c.Target
	z.revokeProgress(prev, next)
	z.discardWithdrawn(prev, next)
	return true
}

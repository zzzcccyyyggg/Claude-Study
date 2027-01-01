package main

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Control events are issued by the local operator. The chat path never
// dispatches a message as one of these operations.
func (z *zoneSession) control(q zoneInput) (row, error) {
	if q.Message != nil || q.Seconds != 0 || q.Sequence != 0 || q.ID != "" || q.Task != "" || q.Answer != "" || q.Slot != 0 || len(q.Params) != 0 ||
		q.Op != "roster" && q.Roster != nil || q.Op != "station-mode" && q.Mode != "" {
		return nil, workspace.ErrInvalid
	}
	switch q.Op {
	case "roster":
		if q.Zone != "" || len(q.Roster) == 0 {
			return nil, workspace.ErrInvalid
		}
		return z.replaceRoster(q.Roster)
	case "station-mode":
		if q.Zone != "" {
			return nil, workspace.ErrInvalid
		}
		if err := z.manager.SetStationMode(z.work, q.Mode); err != nil {
			return nil, err
		}
		for _, route := range z.routes {
			if route.work == z.work {
				route.stationMode = q.Mode
			}
		}
		slot, _ := z.manager.SelectStation(z.work, 0)
		return row{"action": "station-mode", "mode": q.Mode, "slot": slot.Slot}, nil
	}
	var id string
	switch q.Zone {
	case workspace.Work:
		id = z.work
	case workspace.Comm:
		id = z.comm
	default:
		return nil, workspace.ErrInvalid
	}
	action := q.Op
	var err error
	switch q.Op {
	case "zone-start":
		err = z.startManaged(id)
		if err == nil {
			z.orcaRuntime.Forget(id)
		}
		action = "zone-started"
	case "zone-stop":
		err = z.manager.Stop(id)
		if err == nil {
			z.closeVMPorts(id)
		}
		action = "zone-stopped"
	case "zone-status":
	default:
		return nil, workspace.ErrInvalid
	}
	if err != nil {
		return nil, err
	}
	rec, ok := z.manager.Get(id)
	if !ok {
		return nil, workspace.ErrNotFound
	}
	linked := z.manager.Authorize(z.comm, z.work) == nil
	if q.Op != "zone-status" {
		z.wechat.SetReady(z.ingressReady())
	}
	mode := z.stationMode
	if mode == "" {
		mode = "single"
	}
	return row{"action": action, "id": id, "zone": q.Zone, "state": rec.State, "linked": linked, "station_mode": mode}, nil
}

// Historical queue owners keep their original spelling until this route
// installs a roster. Compare the old and new grants under their respective
// rules so that a pending request never changes its sender on upgrade.
func (z *zoneSession) chatRoutes() workspace.ChatRoutes {
	return z.manager.ChatRoutes(z.legacyV34 || z.literalNames)
}

func (z *zoneSession) controlReader() wxbridge.ControlReader {
	return wxbridge.ControlReader{LiteralGroupNames: z.legacyV34}
}

// Inspect the installed roster, including only enabled groups. An old
// literal nickname is changed only by an explicit roster installation.
func (z *zoneSession) needsGroupUpgrade() bool {
	if !z.literalNames || z.legacyV34 {
		return false
	}
	var installed workspace.Record
	if json.Unmarshal([]byte(z.roster), &installed) != nil {
		return true
	}
	return !reflect.DeepEqual(installed.Groups, z.manager.ChatRoutes(false).Project(installed).Groups)
}

func (z *zoneSession) reloadRoster(raw []byte) error {
	if z.legacyMode {
		if err := z.wechat.ReloadControlLegacy(raw); err != nil {
			return err
		}
		z.literalNames = true
		return nil
	}
	if err := z.controlReader().Reload(z.wechat, raw); err != nil {
		return err
	}
	z.literalNames = z.legacyV34
	// All profiles now come from the new roster. A later cold start must
	// not journal a second recovery for overrides already discarded here.
	z.modelsChanged = false
	return nil
}

// A successful roster write also reconciles the stored bridge switch.
// Earlier journals left a failed switch pending until an explicit retry.
func (z *zoneSession) rosterSynced(id string) {
	delete(z.hostContacts, id)
	if z.legacyV25 || !z.manager.CompleteBridgeControl(id) {
		return
	}
	if z.wechat != nil && id == z.comm {
		z.wechat.SetReady(z.ingressReady())
	}
}

func (z *zoneSession) replaceRoster(data []byte) (row, error) {
	prev, ok := z.manager.Get(z.comm)
	if !ok {
		return nil, workspace.ErrNotFound
	}
	if err := z.manager.SetContactsJSON(z.comm, data); err != nil {
		return nil, err
	}
	previous := z.chatRoutes().Project(prev)
	raw, err := z.manager.ControlJSON(z.comm)
	if err == nil {
		// The bridge watches the rendered control file. Saving an equivalent
		// payload must not restart it or clear temporary chat preferences.
		if !z.legacyMode && string(raw) == z.roster && !z.needsGroupUpgrade() {
			z.rosterSynced(z.comm)
			return row{"action": "roster", "contacts": len(prev.Contacts), "groups": len(prev.Groups), "discarded": 0, "removed_files": 0}, nil
		}
		err = z.reloadRoster(raw)
	}
	if err != nil {
		// The bridge checks display-name ambiguity in addition to schema.
		// A rejected reload must leave pending deliveries and both lists intact.
		return nil, errors.Join(err, z.manager.SetContacts(z.comm, prev.Contacts, prev.Groups))
	}
	z.roster = string(raw)
	if x := z.loop.connection; x != nil {
		z.wechat.SetConnection(x.active)
	}
	next, _ := z.manager.Get(z.comm)
	grants := z.chatRoutes().Project(next)
	if _, pending := z.hostContacts[z.comm]; pending {
		// An operator save can repair the same failed installation write
		// as the timer. Hidden management entries grant no delivery rights.
		profile := z.manager.HostProfile()
		if !profile.Private {
			grants.Contacts = nil
		}
		if !profile.Group {
			grants.Groups = nil
		}
	}
	z.revokeProgress(previous, grants)
	discarded, files := z.discardWithdrawn(previous, grants)
	z.rosterSynced(z.comm)
	return row{"action": "roster", "contacts": len(next.Contacts), "groups": len(next.Groups), "discarded": discarded, "removed_files": files}, nil
}

// Decide from the grants themselves. A temporarily stopped or unlinked
// workspace must not lose all of its unrelated requests on a roster change.
func (z *zoneSession) discardWithdrawn(prev, next workspace.Record) (int, int) {
	private := make(map[string]bool)
	groups := make(map[string]workspace.Group)
	for _, p := range next.Contacts {
		private[p.Name] = true
	}
	for _, g := range next.Groups {
		groups[g.Name] = g
	}
	keepOwner := make(map[string]bool)
	for _, p := range prev.Contacts {
		keepOwner[p.Name] = private[p.Name]
	}
	for _, old := range prev.Groups {
		g, ok := groups[old.Name]
		if !ok || g.Agent != old.Agent || g.Self != old.Self {
			delete(groups, old.Name)
			keepOwner[old.Name] = false
			continue
		}
		// Offers are scoped to a peer, not to a particular member.
		keepOwner[g.Name] = true
		for _, name := range old.Members {
			if !slices.Contains(g.Members, name) {
				keepOwner[g.Name] = false
				break
			}
		}
	}
	for peer, keep := range keepOwner {
		if !keep {
			z.activity.Revoke(peer)
			z.revokeOutputs(peer)
			z.outbound.Revoke(peer)
			delete(z.fileJournals, peer)
			z.claims = slices.DeleteFunc(z.claims, func(c claimReceipt) bool { return c.peer == peer })
		}
	}
	z.jobOwners = slices.DeleteFunc(z.jobOwners, func(o stationOwner) bool {
		if o.member == "" {
			return !private[o.peer]
		}
		group, ok := groups[o.peer]
		return !ok || o.member == group.Self || !slices.Contains(group.Members, o.member)
	})
	before := len(z.offers)
	z.offers = slices.DeleteFunc(z.offers, func(a zoneOffer) bool {
		return a.work == z.work && !keepOwner[a.peer]
	})
	discarded := 0
	affected := make(map[string]bool)
	// Retire by monotonically allocated request ID so replay and the live
	// queue expire the same entries from their bounded dedup histories.
	for _, id := range slices.Sorted(maps.Keys(z.turns)) {
		t := z.turns[id]
		if t.work != z.work {
			continue
		}
		if t.member == "" && private[t.peer] {
			continue
		}
		if g, ok := groups[t.peer]; ok && g.Agent == t.agent && t.member != g.Self && slices.Contains(g.Members, t.member) {
			continue
		}
		if z.legacyModel {
			z.backend.Forget(t.session)
		}
		if t.job != nil {
			if s := z.slots[t.stationSlot]; s != nil {
				if t.images != nil {
					for id := range t.images.pending {
						s.forget(id)
					}
				} else {
					s.forget(t.stationJobID)
				}
			}
		}
		z.queue.Discard(id)
		z.discardTurn(id)
		affected[t.thread] = true
		discarded++
	}
	if !z.legacyModel {
		// An active request by a retained member still owns the shared
		// terminal. Do not invalidate it when only a queued member leaves.
		retained := map[string]bool{}
		for _, t := range z.turns {
			if _, pending := z.queue.Progress(t.id); pending && (t.managed() || t.manualBackend) {
				retained[t.session] = true
			}
		}
		for session, peer := range z.terminalOwners {
			if !keepOwner[peer] && !retained[session] {
				z.backend.Relaunch(session, true)
				z.fixture.Relaunch(session, true)
				delete(z.terminalOwners, session)
			}
		}
	}
	for thread := range affected {
		z.wechat.SetBusy(thread, z.hasReady(thread))
	}
	return discarded, before - len(z.offers)
}

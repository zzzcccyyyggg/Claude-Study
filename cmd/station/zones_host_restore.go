package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"time"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Load the primary records first. Controls, homes and station choices are
// located by allocation, never by a username from an incoming request.
func restoreNativeHost(ctx context.Context, seed *hostSeed, epoch time.Time, revision uint8, legacyClock bool) (*zoneSession, error) {
	if seed.ImportID != "" && !validImportID(seed.ImportID) {
		return nil, errHostTree
	}
	tree := seed.Files
	index, e := checkRecordedHostFiles(tree, revision < 14)
	if e != nil {
		return nil, e
	}
	if seed.GroupNotices && (revision < 44 || seed.ImportID == "" || index.Version != 0 || !rawGroupMarkers(tree)) {
		return nil, errHostTree
	}
	if index.History || index.Roles || !hostTime(epoch) || index.Version != 0 && !epoch.Equal(index.At) {
		return nil, errHostTree
	}
	m, e := hostInventory(tree, index, revision)
	if e != nil {
		return nil, errHostTree
	}
	load := m.LoadHostProfile
	if revision >= 39 {
		load = m.LoadInstalledProfile
	}
	feats, e := load(tree[wxbridge.HostLimitsFile])
	if e != nil {
		return nil, errHostTree
	}
	rest := maps.Clone(tree)
	delete(rest, wxbridge.HostStateFile)
	delete(rest, wxbridge.HostLimitsFile)
	delete(rest, wxbridge.HostIndexFile)
	z := newZoneHost(m)
	z.legacyConnection = revision < 10
	z.legacyFiles = revision < 14
	z.legacyMode = revision < 15
	z.legacyV21 = revision < 22
	z.legacyV22 = revision < 23
	z.legacyV23 = revision < 24
	z.legacyV24 = revision < 25
	z.legacyV25 = revision < 26
	z.legacyV26 = revision < 27
	z.legacyV27 = revision < 28
	z.legacyV30 = revision < 31
	z.legacyV31 = revision < 32
	z.legacyV32 = revision < 33
	z.legacyV33 = revision < 34
	z.legacyV34 = revision < 35
	z.legacyV35 = revision < 36
	z.legacyV36 = revision < 37
	z.legacyV37 = revision < 38
	z.legacyV38 = revision < 39
	z.legacyV41 = revision < 42
	z.legacyV42 = revision < 43
	z.observedProfile = revision >= 34
	z.legacyClock = legacyClock
	z.now = epoch.UTC()
	z.processes = ctx.Value(stationProcesses{}) == true
	complete := false
	defer func() {
		if !complete {
			z.close()
		}
	}()
	for id, name := range index.Names {
		if _, ok := m.Get(id); !ok || !workspace.ValidHostDisplayName(name) {
			return nil, errHostTree
		}
		z.names[id] = name
	}
	records := m.List()
	for _, w := range records {
		if w.Role != workspace.Work || w.State == "destroyed" {
			continue
		}
		inputs := map[string][]byte{}
		for short, key := range stationPaths(w) {
			if data, ok := rest[key]; ok {
				inputs[short] = data
				delete(rest, key)
			}
		}
		loadStations := m.LoadNativeStations
		if z.legacyV30 {
			loadStations = m.LoadNativeStationsLegacy
		} else if z.legacyV31 {
			loadStations = m.LoadNativeStationsV31
		} else if z.legacyV33 {
			loadStations = m.LoadNativeStationsV33
		}
		if len(inputs) > 0 && loadStations(w.ID, inputs) != nil {
			return nil, errHostTree
		}
		if z.importStationSeen(w.ID, rest) != nil {
			return nil, errHostTree
		}
	}
	m.ExpireStations(z.now)
	// Allocation numbers are part of existing receipt IDs. A removed
	// communication area leaves a gap, which ID order alone cannot restore.
	if index.Next > 1<<24 {
		return nil, errHostTree
	}
	used := map[uint32]bool{}
	for id, n := range index.Allocations {
		if used[n] || n >= index.Next {
			return nil, errHostTree
		}
		r, ok := m.Get(id)
		if !ok || r.Role != workspace.Comm || r.State == "destroyed" {
			return nil, errHostTree
		}
		used[n] = true
	}
	z.serial = index.Next
	active := index.Active
	for _, c := range records {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if c.Role != workspace.Comm || c.State == "destroyed" {
			continue
		}
		control := takeHostPrefix(rest, hostControl(c.ID))
		savedRoster := len(control["contacts.json"]) > 0
		if len(control) == 0 {
			// Equivalent to sync_control on a host with a missing mount.
			control, e = m.NativeControl(c.ID)
			if e != nil {
				return nil, errHostTree
			}
		}
		mode, seq, e := m.CheckNativeControl(c.ID, control)
		if e != nil {
			return nil, errHostTree
		}
		// A route that already existed before the last profile update still
		// owns its allocation, queue and mode while both chat types are off.
		// Only a checked native route can be recovered in this state.
		_, allocated := index.Allocations[c.ID]
		suspended := !feats.Comm && !z.legacyV33 && allocated && len(rest[hostRouteIndex(c.ID)]) > 0
		if !feats.Comm && !suspended {
			if mode != "" {
				if z.legacyMode {
					return nil, errHostTree
				}
				z.storeMode(c.ID, mode, seq)
			}
			continue
		}
		target, ok := m.Get(c.Target)
		if !ok || !suspended && !m.ValidTarget(c.ID) {
			return nil, errHostTree
		}
		route, e := takeRouteFiles(c, target, control["contacts.json"], rest)
		if e != nil {
			return nil, e
		}
		next := z.serial
		n, assigned := index.Allocations[c.ID]
		if assigned {
			z.serial = n
		}
		if suspended {
			// CheckNativeControl above verified the target and generation.
			z.zoneRoute, e = z.routeWithControl(c.ID, c)
		} else {
			e = z.activate(c.ID)
		}
		if e != nil {
			return nil, errHostTree
		}
		if assigned {
			z.serial = next
		}
		_, indexed := route["snapshot.json"]
		recoverGroup := seed.GroupNotices && savedRoster && feats.Group && feats.Private && !indexed && rawGroupMarkers(route)
		if e = z.loadNativeRoute(&bridgeSeed{Files: route, ImportID: seed.ImportID, GroupNotices: recoverGroup}, true, revision); e != nil {
			return nil, e
		}
		if revision >= 44 && index.Version == 0 && feats.Group && !feats.Private {
			z.recordGroupRestarts(route)
		}
		for _, claim := range z.claims {
			if !assigned || claim.id != fmt.Sprintf("claim-%x-%s", n, claim.fileID) {
				return nil, errHostTree
			}
		}
		if mode != "" {
			z.controlMode, z.controlSeq = mode, seq
			// A stale request must not undo a subsequent in-chat /resume.
			if z.legacyMode {
				z.wechat.SetMode(mode, uint64(seq))
			}
		}
		if index.Version == 0 && active == "" {
			active = c.ID
		}
	}
	if len(rest) != 0 {
		return nil, errHostTree
	}
	if active != "" {
		if r := z.routes[active]; r != nil {
			z.zoneRoute = r
		} else {
			return nil, errHostTree
		}
	} else {
		z.zoneRoute = &zoneRoute{}
	}
	complete = true
	return z, nil
}

func (z *zoneSession) preFileBackup() bool {
	if z.history == nil {
		return false
	}
	for _, r := range z.history.Events {
		if r.Revision >= 9 {
			return false
		}
	}
	return true
}

func readHostSnapshot(ctx context.Context, tree wxbridge.BridgeTree) (*zoneSession, error) {
	return readRoleSnapshot(ctx, tree, false)
}

func readRoleSnapshot(ctx context.Context, tree wxbridge.BridgeTree, requireRoles bool) (*zoneSession, error) {
	m, e := checkHostFiles(tree)
	if e != nil {
		return nil, e
	}
	units := hasHostUnits(tree)
	withRoles := m.Roles || m.Version == 0 && units
	if !withRoles && (requireRoles || units) {
		return nil, errHostTree
	}
	if m.History {
		// A full backup must reproduce the same native files when materialized.
		// Verify this independently of the digest table before accepting it.
		return restoreZonesChecked(ctx, tree[wxbridge.HostHistoryFile], func(z *zoneSession) bool {
			// Rebuild every allocation under one format. Omitting a single
			// peer history must not be mistaken for a legacy backup.
			matches := func(projected wxbridge.BridgeTree, err error) bool {
				if err == nil && m.Roles {
					projected, _, err = syncHostRoles(projected)
				}
				return err == nil && maps.EqualFunc(projected, tree, bytes.Equal)
			}
			valid := matches(z.projectHostTargets(true, true, m.Turns, m.Targets))
			if !valid && !m.Turns && z.preFileBackup() {
				// Earlier projections omitted file ledgers. Compare the old
				// projection as a whole, never mix fields across formats.
				valid = matches(z.projectHost(true, false))
			}
			return valid
		})
	}
	if withRoles {
		tree, e = stripHostRoles(tree, m)
		if e != nil {
			return nil, e
		}
	}
	epoch := m.At
	if m.Version == 0 {
		if !withRoles {
			tree, e = initialTaskPolicies(tree)
			if e != nil {
				return nil, e
			}
		}
		epoch = time.Now().UTC()
	}
	seed := &hostSeed{Files: tree, ImportID: freshImportID(), GroupNotices: m.Version == 0 && rawGroupMarkers(tree)}
	history := &zoneHistory{Version: 1, QueueClock: true, SeedRevision: zoneRevision, Host: seed, Epoch: epoch}
	if !history.chargeSeed() {
		return nil, errHistoryCapacity
	}
	z, e := restoreNativeHost(ctx, seed, epoch, zoneRevision, false)
	if e != nil {
		return nil, e
	}
	history.Epoch = z.now
	z.history = history
	if !z.roomForRecovery("") {
		z.close()
		return nil, errHistoryCapacity
	}
	return z, nil
}

func transferHost(ctx context.Context, op, src, dst string, w io.Writer) error {
	if separateTrees(src, dst) != nil {
		return errHostTree
	}
	var tree wxbridge.BridgeTree
	var synced roleSync
	var e error
	switch op {
	case "host-export", "host-backup", "host-role-export", "host-role-backup":
		store, e := wxbridge.OpenTransferStore(src, false)
		if e != nil {
			return e
		}
		defer store.Close()
		session, e := loadStoredForExport(ctx, store)
		if e != nil {
			return e
		}
		defer session.close()
		tree, e = session.hostFiles(op == "host-backup" || op == "host-role-backup")
		if e == nil && (op == "host-role-export" || op == "host-role-backup") {
			tree, _, e = syncHostRoles(tree)
		}
		if e != nil {
			return e
		}
	case "host-import", "host-role-import", "host-role-sync":
		tree, e = wxbridge.ReadHostTree(src)
		if e == nil && op == "host-role-sync" {
			tree, synced, e = syncHostRoles(tree)
		}
		if e != nil {
			return e
		}
	default:
		return errHostTree
	}
	// Preflight both directions before reserving a fresh destination.
	check, e := readRoleSnapshot(ctx, tree, op == "host-role-import")
	if e != nil {
		return e
	}
	defer check.close()
	if op == "host-import" || op == "host-role-import" {
		store, e := wxbridge.OpenTransferStore(dst, true)
		if e != nil {
			return e
		}
		defer store.Close()
		if e = check.save(store, ""); e != nil {
			return e
		}
	} else if e = tree.WriteHostNew(dst); e != nil {
		return e
	}
	_, backup := tree[wxbridge.HostHistoryFile]
	panel := "-offline-panel-store"
	cli := "-offline-zones-store"
	if check.history.Empty {
		panel = "-offline-panel-empty-store"
		cli = "-offline-zones-empty-store"
	}
	reply := row{"action": op, "files": len(tree), "zones": len(check.manager.List()), "routes": len(check.routes), "comm": check.comm, "work": check.work, "history": backup, "panel": panel, "cli": cli}
	if op == "host-role-sync" {
		reply["updated"], reply["reload_required"] = synced.Updated, synced.Reload
	}
	return json.NewEncoder(w).Encode(reply)
}

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"time"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Load the primary records first. Controls, homes and station choices are
// located by allocation, never by a username from an incoming request.
func restoreNativeHost(ctx context.Context, tree wxbridge.BridgeTree, epoch time.Time) (*zoneSession, error) {
	index, e := checkHostFiles(tree)
	if e != nil {
		return nil, e
	}
	if index.History || !hostTime(epoch) || index.Version != 0 && !epoch.Equal(index.At) {
		return nil, errHostTree
	}
	m, e := workspace.LoadNativeState(tree[wxbridge.HostStateFile])
	if e != nil {
		return nil, errHostTree
	}
	feats, e := m.LoadHostProfile(tree[wxbridge.HostLimitsFile])
	if e != nil {
		return nil, errHostTree
	}
	rest := maps.Clone(tree)
	delete(rest, wxbridge.HostStateFile)
	delete(rest, wxbridge.HostLimitsFile)
	delete(rest, wxbridge.HostIndexFile)
	z := newZoneHost(m)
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
		if len(inputs) > 0 && m.LoadNativeStations(w.ID, inputs) != nil {
			return nil, errHostTree
		}
	}
	m.ExpireStations(z.now)
	active := index.Active
	for _, c := range records {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if c.Role != workspace.Comm || c.State == "destroyed" {
			continue
		}
		control := takeHostPrefix(rest, hostControl(c.ID))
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
		if !feats.Comm {
			if mode != "" {
				return nil, errHostTree
			}
			continue
		}
		target, ok := m.Get(c.Target)
		if !ok || !m.ValidTarget(c.ID) {
			return nil, errHostTree
		}
		route, e := takeRouteFiles(c, target, control["contacts.json"], rest)
		if e != nil {
			return nil, e
		}
		if e = z.activate(c.ID); e != nil {
			return nil, errHostTree
		}
		if e = z.loadNativeRoute(&bridgeSeed{Files: route}, true); e != nil {
			return nil, e
		}
		if mode != "" {
			z.controlMode, z.controlSeq = mode, seq
			// A stale request must not undo a subsequent in-chat /resume.
			z.wechat.SetMode(mode, uint64(seq))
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

func readHostSnapshot(ctx context.Context, tree wxbridge.BridgeTree) (*zoneSession, error) {
	m, e := checkHostFiles(tree)
	if e != nil {
		return nil, e
	}
	if m.History {
		// A full backup must reproduce the same native files when materialized.
		// Verify this independently of the digest table before accepting it.
		z, e := restoreZones(ctx, tree[wxbridge.HostHistoryFile])
		if e != nil {
			return nil, e
		}
		projected, e := z.hostFiles(true)
		if e != nil || !maps.EqualFunc(projected, tree, bytes.Equal) {
			z.close()
			return nil, errHostTree
		}
		return z, nil
	}
	epoch := m.At
	if m.Version == 0 {
		epoch = time.Now().UTC()
	}
	seed := &hostSeed{Files: tree}
	used := len(nativeJSON(seed)) + 16
	if used > historyLimit-64*1024 {
		return nil, errHistoryCapacity
	}
	z, e := restoreNativeHost(ctx, tree, epoch)
	if e != nil {
		return nil, e
	}
	z.history = &zoneHistory{Version: 1, Host: seed, Epoch: z.now, used: used}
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
	var e error
	switch op {
	case "host-export", "host-backup":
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
		tree, e = session.hostFiles(op == "host-backup")
		if e != nil {
			return e
		}
	case "host-import":
		tree, e = wxbridge.ReadHostTree(src)
		if e != nil {
			return e
		}
	default:
		return errHostTree
	}
	// Preflight both directions before reserving a fresh destination.
	check, e := readHostSnapshot(ctx, tree)
	if e != nil {
		return e
	}
	defer check.close()
	if op == "host-import" {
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
	return json.NewEncoder(w).Encode(row{"action": op, "files": len(tree), "zones": len(check.manager.List()), "routes": len(check.routes), "comm": check.comm, "work": check.work, "history": backup, "panel": panel, "cli": cli})
}

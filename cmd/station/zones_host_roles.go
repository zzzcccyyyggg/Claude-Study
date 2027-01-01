package main

import (
	"bytes"
	"maps"
	"strings"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

const hostUnits = "etc/systemd/system/"

func hasHostUnits(tree wxbridge.BridgeTree) bool {
	for k := range tree {
		if strings.HasPrefix(k, hostUnits) {
			return true
		}
	}
	return false
}

// Role files are derived from saved allocations. They are never interpreted
// as service instructions. Directory permissions in these observations are
// metadata only: on disk every transfer still uses private storage.
type roleSync struct {
	Updated []string
	Reload  []string
}

func roleManager(tree wxbridge.BridgeTree, index hostManifest) (*workspace.Manager, error) {
	m, err := hostInventory(tree, index, zoneRevision)
	if err != nil {
		return nil, errHostTree
	}
	if _, err = m.LoadInstalledProfile(tree[wxbridge.HostLimitsFile]); err != nil {
		return nil, errHostTree
	}
	return m, nil
}

func reindexRoles(tree wxbridge.BridgeTree, index hostManifest, roles bool) {
	if index.Version == 0 {
		return
	}
	index.Roles = roles
	index.Hashes = make(map[string]string, len(tree)-1)
	for k, v := range tree {
		if k != wxbridge.HostIndexFile {
			index.Hashes[k] = digestFile(v)
		}
	}
	tree[wxbridge.HostIndexFile] = nativeJSON(index)
}

// Rebuild the role-managed subset of a previously checked host projection.
// A stale managed unit can be upgraded. Conflicting units, unknown owners
// and incomplete state abort before any destination directory is reserved.
func syncHostRoles(tree wxbridge.BridgeTree) (wxbridge.BridgeTree, roleSync, error) {
	result := roleSync{Updated: []string{}, Reload: []string{}}
	index, err := inspectHostFiles(tree, false)
	if err != nil {
		return nil, result, err
	}
	m, err := roleManager(tree, index)
	if err != nil {
		return nil, result, err
	}
	out := maps.Clone(tree)
	for _, c := range m.List() {
		if c.Role != workspace.Comm || c.State == "destroyed" {
			continue
		}
		files, err := workspace.CommRoleFiles(c.ID)
		if err != nil {
			return nil, result, errHostTree
		}
		base := hostControl(c.ID)
		for _, leaf := range []string{"off", "contacts.json", "target-home"} {
			files[base+leaf] = nil
		}
		entries := make(map[string]workspace.ManagedEntry)
		for key := range files {
			if data, ok := tree[key]; ok {
				entries[key] = workspace.ManagedEntry{Kind: "file", Name: key, Data: data, Mode: 0644}
			}
		}
		prep, err := m.PrepareCommRole(c.ID, entries, 0, false)
		if err != nil {
			return nil, result, err
		}
		changed := false
		for key := range files {
			cur, exists := entries[key]
			old, had := tree[key]
			if exists == had && bytes.Equal(cur.Data, old) {
				continue
			}
			changed = true
			if exists {
				out[key] = cur.Data
			} else {
				delete(out, key)
			}
		}
		if changed {
			result.Updated = append(result.Updated, c.ID)
		}
		if prep.Reload {
			result.Reload = append(result.Reload, c.ID)
		}
	}
	// Either the whole observed input or the entire repaired projection
	// must match the original index. Never mix hashes from both snapshots.
	// This permits restoring a missing role file without trusting a changed
	// user, station, queue, mode request or attachment.
	if !index.matches(tree) && !index.matches(out) {
		return nil, result, errHostTree
	}
	reindexRoles(out, index, true)
	if _, err = checkHostFiles(out); err != nil {
		return nil, result, err
	}
	return out, result, nil
}

// A native migration validates every allocation before dropping the derived
// previews. The session then has exactly the earlier v28 seed format, including
// its original storage budget. Re-export regenerates units from current state.
func stripHostRoles(tree wxbridge.BridgeTree, index hostManifest) (wxbridge.BridgeTree, error) {
	m, err := roleManager(tree, index)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(tree)
	for _, c := range m.List() {
		if c.Role != workspace.Comm || c.State == "destroyed" {
			continue
		}
		files, err := workspace.CommRoleFiles(c.ID)
		if err != nil {
			return nil, errHostTree
		}
		for key, want := range files {
			if !bytes.Equal(tree[key], want) {
				return nil, errHostTree
			}
			delete(out, key)
		}
		// NativeControl also validates roster, mode and off on the normal
		// restore path. Unlike a legacy export the bind must be complete.
		if len(tree[hostControl(c.ID)+"target-home"]) == 0 || len(tree[hostControl(c.ID)+"contacts.json"]) == 0 {
			return nil, errHostTree
		}
	}
	if hasHostUnits(out) {
		return nil, errHostTree
	}
	reindexRoles(out, index, false)
	return out, nil
}

package main

import (
	"maps"
	"strings"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

// A plain copy may contain compute.set_tiers before any station existed.
// Normalize only that initial seed, before charging and saving its history.
// The normal loader still validates every policy and all replayed documents.
func initialTaskPolicies(tree wxbridge.BridgeTree) (wxbridge.BridgeTree, error) {
	if _, ok := tree[wxbridge.HostIndexFile]; ok {
		return nil, errHostTree
	}
	if _, ok := tree[wxbridge.HostHistoryFile]; ok {
		return nil, errHostTree
	}
	var manager *workspace.Manager
	var seed wxbridge.BridgeTree
	for key := range tree {
		base, ok := strings.CutSuffix(key, "/policy.json")
		if !ok || !strings.HasPrefix(base, "var/lib/workspace-compute/") {
			continue
		}
		id := strings.TrimPrefix(base, "var/lib/workspace-compute/")
		if tree[base+"/stations.json"] != nil || tree["run/workspace-compute/"+id+"/stations.json"] != nil {
			continue
		}
		if manager == nil {
			var err error
			if _, err = workspace.ParseOfflineTaskProfile(tree[wxbridge.HostLimitsFile]); err != nil {
				return nil, errHostTree
			}
			manager, err = workspace.LoadNativeState(tree[wxbridge.HostStateFile])
			if err != nil {
				return nil, errHostTree
			}
			seed = maps.Clone(tree)
		}
		w, found := manager.Get(id)
		if !found || w.Role != workspace.Work || w.State == "destroyed" || w.State == "destroying" {
			return nil, errHostTree
		}
		paths := stationPaths(w)
		for _, path := range paths {
			if _, present := tree[path]; present && path != key {
				return nil, errHostTree
			}
		}
		// An empty private registry grants no slot, pairing or live state.
		seed[paths["compute/registry.json"]] = []byte("{\"mode\":\"single\",\"slots\":{}}\n")
	}
	if seed != nil {
		return seed, nil
	}
	return tree, nil
}

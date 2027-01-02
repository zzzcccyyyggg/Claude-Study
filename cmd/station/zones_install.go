package main

import (
	"context"
	"encoding/json"
	"io"

	"wscompute/internal/hostinstall"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

func hostInstallPlan(ctx context.Context, src string) (*hostinstall.Plan, error) {
	tree, err := wxbridge.ReadHostTree(src)
	if err != nil {
		return nil, err
	}
	index, err := checkHostFiles(tree)
	if err != nil || index.History || index.Version != 1 {
		return nil, errHostTree
	}
	// Use the exact same semantic validation as host-import. Hashes alone cannot
	// establish ownership of an attachment or membership of a communication area.
	z, err := readHostSnapshot(ctx, tree)
	if err != nil {
		return nil, err
	}
	defer z.close()
	if z.manager.HostRefreshPending() || z.manager.HasPendingComponents() || z.manager.HasFileServiceObservations() || z.hostContactsPending() {
		return nil, errHostTree
	}
	records := z.manager.List()
	var gates []string
	for _, r := range records {
		if r.State == "destroyed" || r.Role != workspace.Work {
			continue
		}
		status, err := z.manager.ComputeStatus(r.ID)
		if err != nil {
			return nil, err
		}
		for _, station := range status.Stations {
			if station.Paired || station.Waiting {
				gates = append(gates, r.ID)
				break
			}
		}
	}
	return hostinstall.Build(records, gates, tree)
}

func installHost(ctx context.Context, action, src, dest string, out io.Writer) error {
	if action != "host-plan" && separateTrees(src, dest) != nil {
		return errHostTree
	}
	p, err := hostInstallPlan(ctx, src)
	if err != nil {
		return err
	}
	switch action {
	case "host-plan":
	case "host-install":
		err = p.Install(ctx, dest)
	case "host-verify":
		err = p.Verify(ctx, dest)
	case "host-repair":
		err = p.RepairPermissions(ctx, dest)
	case "host-remove":
		err = p.Remove(ctx, dest)
	default:
		return errHostTree
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(struct {
		Action string `json:"action"`
		*hostinstall.Plan
	}{action, p})
}

func installHostUpgrade(ctx context.Context, oldSrc, newSrc, dest string, out io.Writer) error {
	if separateTrees(oldSrc, newSrc) != nil || separateTrees(newSrc, dest) != nil || separateTrees(oldSrc, dest) != nil {
		return errHostTree
	}
	previous, err := hostInstallPlan(ctx, oldSrc)
	if err != nil {
		return err
	}
	next, err := hostInstallPlan(ctx, newSrc)
	if err != nil {
		return err
	}
	if err = next.Upgrade(ctx, previous, dest); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(struct {
		Action   string            `json:"action"`
		Previous *hostinstall.Plan `json:"previous"`
		*hostinstall.Plan
	}{"host-upgrade", previous, next})
}

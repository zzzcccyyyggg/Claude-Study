package main

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"time"

	"wscompute/xfer"
)

// Read the directories through the same protocol and live grants used by
// delivery. Counts describe committed directory entries, never filenames,
// message contents, machine paths, credentials or process identifiers.
func (z *zoneSession) runtimeStatus(ctx context.Context, q zoneInput) (row, error) {
	if z.legacyStorage || z.replaying || !z.ingressReady() || z.wechat.Mode() != "auto" || !reflect.DeepEqual(q, zoneInput{Op: "runtime-status"}) {
		return nil, errNoTurn
	}
	stations := []row{}
	for _, n := range slices.Sorted(maps.Keys(z.slots)) {
		s := z.slots[n]
		if !z.manager.CanCollectStationJob(z.comm, z.work, n) {
			continue
		}
		stations = append(stations, row{"slot": n, "process": s.worker != nil || s.proxy != nil, "connected": s.liveStatus().Online, "outstanding": z.stationInUse(n)})
	}
	out := row{"action": "runtime-status", "work": z.work, "comm": z.comm, "stations": stations}
	if z.cli != nil {
		out["assistant"] = row{"transport": "orca", "bound": z.cliBound()}
	}
	if h := z.assistantHost; h != nil {
		out["assistant"] = row{"connected": h.worker.connected(), "active": len(h.receipts), "stats": h.stats}
	}
	if z.manager.AuthorizeFiles(z.comm, z.work) != nil {
		return out, nil
	}
	if z.xferWorker != nil {
		connected := z.xferWorker.Connected()
		out["transfer"] = row{"connected": connected}
		if !connected {
			return out, nil
		}
	}
	inspect, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	files := row{"disk": z.processes}
	total, committed := 0, int64(0)
	listed := func(server *xfer.Server, side string) error {
		if server == nil {
			return nil
		}
		client := server.Client(func() error { return z.manager.AuthorizeFiles(z.comm, z.work) })
		list, e := client.ListPage(inspect, side)
		if e != nil {
			return errNoTurn
		}
		if list.Truncated {
			files["truncated"] = true
		}
		total += len(list.Items)
		for _, item := range list.Items {
			committed += item.Size
		}
		return nil
	}
	if err := listed(z.inbox, "in"); err != nil {
		return nil, err
	}
	files["in"] = total
	total = 0
	if z.outputs != nil {
		if err := listed(z.outputs.server, "out"); err != nil {
			return nil, err
		}
	}
	files["workspace"] = total
	total = 0
	for _, t := range z.turns {
		if t.channel != nil && z.permitted(t) {
			if err := listed(t.channel.server, "out"); err != nil {
				return nil, err
			}
		}
	}
	files["results"], files["bytes"] = total, committed
	out["files"] = files
	return out, nil
}

package main

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"time"

	"wscompute/orca"
)

// Do not commit a store image that could not record its own cold start.
// Reserve at most one record per recovery kind, shared across routes.
func (z *zoneSession) roomForRecovery(fence string, reserved ...zoneInput) bool {
	h := z.history
	if z.hasStaleStage() && !slices.ContainsFunc(reserved, func(q zoneInput) bool {
		return q.Op == "xfer-sweep" && q.Mode == "recover-staged"
	}) {
		reserved = append(reserved, zoneInput{Op: "xfer-sweep", Mode: "recover-staged"})
	}
	if fence != "" {
		reserved = append(reserved, zoneInput{Op: "interrupted", ID: fence})
	}
	for _, r := range z.routes {
		if r.hasPendingJob() {
			reserved = append(reserved, zoneInput{Op: "lost-jobs"})
			break
		}
	}
routes:
	for _, r := range z.routes {
		if r.modelsChanged {
			reserved = append(reserved, zoneInput{Op: "auto-recover"})
			break routes
		}
		for _, item := range r.queue.Pending() {
			// Begin may already have claimed this fixed job in memory.
			// Its durable history still ends immediately before that claim.
			if t := r.turns[item.ID]; item.ID == fence || t != nil && t.job != nil {
				continue
			}
			if p, ok := r.queue.Progress(item.ID); ok && p.Phase == "sending" && p.RetryID == "" {
				reserved = append(reserved, zoneInput{Op: "auto-recover"})
				break routes
			}
		}
	}
	if len(reserved) == 0 {
		return true
	}
	if h == nil || h.full || len(h.Events)+len(reserved) > historyCount {
		return false
	}
	used := h.used
	for _, q := range reserved {
		rec := zoneRecord{Dispatch: true, Revision: zoneRevision, Request: q}
		for i := range rec.Result {
			rec.Result[i] = 255
		}
		b, err := json.Marshal(rec)
		if err != nil {
			return false
		}
		used += len(b) + 1
	}
	return used <= historyLimit-256
}

// Only a recovery recorded by the durable loader can be replayed. A plain
// log resume never introduces new transitions.
func (z *zoneSession) autoRecover(ctx context.Context, q zoneInput) (row, error) {
	if !z.replaying || !reflect.DeepEqual(q, zoneInput{Op: "auto-recover"}) {
		return nil, errRestore
	}
	out, e := z.recoverUncertain(ctx)
	if e != nil || out == nil {
		return nil, errRestore
	}
	return out, nil
}

// Only restart the handoff queue. A cold start may already have confirmed
// that the station owns some direct submissions. Manual recovery passes nil.
func (z *zoneSession) recoverQueue(keep []orca.Receipt) (row, error) {
	saved, err := z.queue.Snapshot()
	if err != nil {
		return nil, err
	}
	restored, err := orca.RestoreWithPendingJobs(saved, func() time.Time { return z.now }, keep)
	if err != nil {
		return nil, err
	}
	pending := z.queue.Pending()
	z.queue = restored
	for _, p := range pending {
		if _, ok := restored.Progress(p.ID); ok {
			continue
		}
		if t := z.turns[p.ID]; t != nil {
			z.completed(t, false)
			t.closeTransfer()
			t.inputs = nil
			t.output = nil
			t.canCompute = false
			z.wechat.SetBusy(t.thread, z.hasReady(t.thread))
		}
	}
	return row{"action": "recovered", "pending": len(z.turns)}, nil
}

// A cold start covers inactive routes as well as the selected route. Use
// queue order within each allocation and keep the selected route unchanged.
// An opaque retry ID means the handoff can still be reconciled by the owner.
func (z *zoneSession) recoverUncertain(ctx context.Context) (row, error) {
	selected := z.zoneRoute
	defer func() { z.zoneRoute = selected }()
	var ids []string
	reset := 0
	for _, key := range slices.Sorted(maps.Keys(z.routes)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := z.routes[key]
		if !z.legacyModel && r.modelsChanged {
			r.resetModels()
			reset++
		}
		start := len(ids)
		var keep []orca.Receipt
		for _, item := range r.queue.Pending() {
			p, ok := r.queue.Progress(item.ID)
			if !ok {
				return nil, errRestore
			}
			if p.Phase != "sending" || p.RetryID != "" {
				continue
			}
			t := r.turns[item.ID]
			if t == nil || t.id != item.ID || t.work != r.work || t.work != item.Workspace || t.session != item.Session || t.thread != item.Sender || t.agent != item.Agent {
				return nil, errRestore
			}
			if t.job != nil {
				keep = append(keep, item)
				continue
			}
			ids = append(ids, item.ID)
		}
		if start == len(ids) {
			continue
		}
		z.zoneRoute = r
		if _, e := z.recoverQueue(keep); e != nil {
			return nil, e
		}
	}
	if reset > 0 {
		return row{"action": "auto-recovered", "requests": ids, "reset_models": reset}, nil
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return row{"action": "auto-recovered", "requests": ids}, nil
}

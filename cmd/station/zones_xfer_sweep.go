package main

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"time"

	"wscompute/wxbridge"
	"wscompute/xfer"
)

// The inbox belongs to one allocation. It is never swept implicitly, even
// on startup. Neither the output directory nor an active turn is a target.
func (z *zoneSession) xferSweep(ctx context.Context, q zoneInput) (row, error) {
	if z.legacyArchive || !reflect.DeepEqual(q, zoneInput{Op: "xfer-sweep", Mode: q.Mode, Days: q.Days}) {
		return nil, errNoTurn
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q.Mode == "recover-staged" {
		if !z.replaying || q.Days != 0 || !z.hasStaleStage() {
			return nil, errRestore
		}
		return z.sweepAllStages(), nil
	}
	if z.wechat == nil || !z.ingressReady() || z.wechat.Mode() != "auto" || z.manager.AuthorizeFiles(z.comm, z.work) != nil {
		return nil, errNoTurn
	}
	out := row{"action": "xfer-sweep", "mode": q.Mode, "comm": z.comm, "work": z.work, "removed": 0}
	switch q.Mode {
	case "startup":
		if q.Days != 0 {
			return nil, errNoTurn
		}
		out["removed"] = z.sweepStage()
	case "in":
		if q.Days < 1 || q.Days > 3650 || z.wechat.HasStagedBatch() {
			return nil, errNoTurn
		}
		out["days"] = q.Days
		if z.inbox != nil {
			m, comm, work := z.manager, z.comm, z.work
			c := z.inbox.Client(func() error { return m.AuthorizeFiles(comm, work) })
			call, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			n, err := c.Sweep(call, q.Days)
			if err != nil {
				return nil, err
			}
			out["removed"] = n
			cutoff := z.now.Add(-time.Duration(q.Days) * 24 * time.Hour)
			var expired []string
			for name, stamp := range z.inboxTimes {
				if stamp.Before(cutoff) {
					expired = append(expired, name)
				}
			}
			for _, name := range expired {
				// A disk sweep may fail to unlink one of the candidates.
				if n != len(expired) {
					if _, e := z.inbox.Input(name); e != xfer.ErrNotFound {
						continue
					}
				}
				delete(z.inboxTimes, name)
			}
		}
	default:
		return nil, errNoTurn
	}
	return out, nil
}

func staleOutputNote(n *dispatchNote, now time.Time) bool {
	return n.kind == "output" && n.attachment != nil && n.file != nil && wxbridge.StaleStage(now, n.stagedAt)
}

func staleTurnFile(t *zoneTurn, now time.Time) bool {
	return t != nil && t.presented && t.output != nil && t.decision != nil && t.decision.Status == "queued" && wxbridge.StaleStage(now, t.stagedAt)
}

// This check also reserves space for a single cold-start history event.
func (z *zoneSession) hasStaleStage() bool {
	for _, r := range z.routes {
		for i := range r.dispatch.notes {
			if staleOutputNote(&r.dispatch.notes[i], z.now) {
				return true
			}
		}
		for _, t := range r.turns {
			if staleTurnFile(t, z.now) {
				return true
			}
		}
	}
	return false
}

func (z *zoneSession) recoverStaged(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !z.hasStaleStage() {
		return nil
	}
	q := zoneInput{Op: "xfer-sweep", Mode: "recover-staged"}
	if !z.roomForRecovery("") {
		return errHistoryCapacity
	}
	out := z.sweepAllStages()
	z.history.append(zoneRecord{Dispatch: true, Revision: zoneRevision, Request: q, Result: rowHash(out)})
	if z.history.full {
		return errHistoryCapacity
	}
	return nil
}

// The selected allocation must survive a cold start, even when an inactive
// communication area has several old copies. Stable ordering keeps replay
// independent of map iteration order.
func (z *zoneSession) sweepAllStages() row {
	selected := z.zoneRoute
	defer func() { z.zoneRoute = selected }()
	total := 0
	byRoute := map[string]int{}
	for _, key := range slices.Sorted(maps.Keys(z.routes)) {
		z.zoneRoute = z.routes[key]
		if n := z.sweepStage(); n > 0 {
			byRoute[key] = n
			total += n
		}
	}
	return row{"action": "xfer-sweep", "mode": "recover-staged", "removed": total, "routes": byRoute}
}

// Collapse the missing-copy observation into one issue with a fresh ID.
// Old media receipts are no longer valid. No UI attempt or pacing slot
// is consumed by cleanup. Recipients and grants are checked at presentation.
func (z *zoneSession) missingStage(peer, member, agent, name string, standalone bool) {
	z.noteProblem("send-failed")
	z.recordFile(peer, name, "failed", false)
	result := wxbridge.DrainResult{Kind: "file", Reason: "missing", Notice: true}
	text := result.NoticeText(name)
	if !standalone {
		text = "本回合的附件暂存已过期，未能发送附件。需要时请重新生成。"
	}
	to := peer
	if member != "" {
		to = z.wechat.PrimaryContact()
		text = "群「" + peer + "」" + text
	}
	if note := z.bridgeNotice("delivery-issue", text, to, peer, member, agent, true); note != nil && standalone && member == "" {
		note.privateNotice = &privateNotice{Reason: "missing", Name: name}
	}
}

func (z *zoneSession) sweepStage() int {
	var missing []dispatchNote
	z.dispatch.notes = slices.DeleteFunc(z.dispatch.notes, func(n dispatchNote) bool {
		if !staleOutputNote(&n, z.now) {
			return false
		}
		// The original version may already have been replaced under the same
		// name. Only the corresponding delivery ID can change its visible state.
		if z.outputs != nil && n.file.ID != "" {
			if e := z.outputs.entries[n.attachment.Name]; e != nil && e.fileID == n.file.ID {
				e.state = "failed"
			}
		}
		n.attachment = nil
		missing = append(missing, n)
		return true
	})
	for _, n := range missing {
		z.missingStage(n.peer, n.member, n.agent, n.file.Name, true)
	}
	removed := len(missing)
	for _, id := range slices.Sorted(maps.Keys(z.turns)) {
		t := z.turns[id]
		if !staleTurnFile(t, z.now) {
			continue
		}
		msg, ok := z.queue.PendingReply(id)
		if !ok {
			continue
		}
		parts, _ := z.splitReply(msg.Text, t)
		name := t.output.Name
		t.output = nil
		t.decision.Status, t.decision.Reason = "failed", "missing"
		t.stagedAt = time.Time{}
		if t.dispatch.cursor.index >= len(parts) {
			// All text has already been handled. Removing the final file must not
			// leave a cursor beyond the end, or acknowledge a different queue head.
			z.queue.Discard(id)
			z.discardTurn(id)
		}
		z.missingStage(t.peer, t.member, t.agent, name, false)
		removed++
	}
	return removed
}

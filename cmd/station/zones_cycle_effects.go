package main

import (
	"fmt"
	"slices"
	"time"
	"wscompute/wxbridge"
)

func (z *zoneSession) outboxPeer() string {
	i, t, err := z.dispatchFront()
	if err != nil {
		return ""
	}
	if t != nil {
		return t.peer
	}
	return z.dispatch.notes[i].to
}

func (z *zoneSession) sendCount() int {
	n := len(z.dispatch.notes) + len(z.claims)
	for _, t := range z.turns {
		if t.dispatch.completed == 0 {
			continue
		}
		if z.legacyV19 {
			n++
			continue
		}
		// PendingReply reads every queue position without presenting a
		// delivery, scanning a workspace file or skipping a paused grant.
		msg, ok := z.queue.PendingReply(t.id)
		if !ok {
			continue
		}
		parts, _ := z.splitReply(msg.Text, t)
		remaining := len(parts) - t.dispatch.cursor.index
		// Before the first successful scan only the answer is in sendq.
		// Later files in a batch already have their own dispatch notes.
		if t.decision != nil && (t.decision.Status == "offered" || t.output != nil) {
			remaining++
		}
		n += max(0, remaining)
	}
	return n
}

func (z *zoneSession) loopStatus(state string, at time.Time) row {
	unix := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.Unix()
	}
	peers := z.wechat.ChatState()
	contacts := 0
	current := ""
	queued := map[string]int{}
	for i, p := range peers {
		if !p.Group {
			contacts++
		}
		if p.Name == z.loop.current || current == "" {
			current = p.Agent
		}
		for _, t := range z.wechat.DispatchTargets(p.Name) {
			key := t.Agent
			if len(peers) > 1 {
				key = fmt.Sprintf("%d-%s", i+1, key)
			}
			queued[key] = z.targetStatus(t.Thread).pending
		}
	}
	why := ""
	if z.loop.blocked {
		why = "not-ready"
	}
	if z.connectionDown() {
		why = z.loop.connection.active.Why
		current = ""
		queued = map[string]int{}
		if z.connectionIdle() {
			return row{"action": "bridge-status", "version": "D5", "state": "not-ready", "why": why,
				"updated_at": unix(at), "manual": z.wechat.Mode() == "manual", "contacts": 0, "groups": 0, "contacts_bad": false,
				"queued": 0, "current": "", "sendq": 0, "last_in": int64(0), "last_out": int64(0), "notes": []string{}, "timing": nil}
		}
	}
	return row{"action": "bridge-status", "version": "D5", "state": state, "why": why,
		"updated_at": unix(at), "manual": z.wechat.Mode() == "manual", "contacts": contacts, "groups": len(peers) - contacts, "contacts_bad": false,
		"queued": queued, "current": current, "sendq": z.sendCount(), "last_in": unix(z.dispatch.lastIn), "last_out": unix(z.dispatch.lastOut),
		"notes": append([]string{}, z.delivery.problems...), "timing": z.delivery.timing}
}

func (z *zoneSession) housekeep(out row, free *int64) {
	var contacts []string
	for _, p := range z.wechat.ChatState() {
		if !p.Group {
			contacts = append(contacts, p.Name)
		}
	}
	entries := make([]wxbridge.ArchiveItem, len(z.delivery.unsent))
	for i, v := range z.delivery.unsent {
		entries[i] = wxbridge.ArchiveItem{Store: v.peer, Folder: "unsent", Name: fmt.Sprintf("%d.txt", i), Modified: v.at}
	}
	// One timer covers both legacy in-memory segments and current archives.
	legacy := len(entries)
	for _, r := range z.archive.records {
		entries = append(entries, r.item)
	}
	h := z.loop.house.Check(z.now, false, free, contacts, entries)
	if !h.Ran {
		return
	}
	if h.Low {
		z.noteProblem("disk-low")
	}
	slices.Sort(h.Drop)
	for i := len(h.Drop) - 1; i >= 0; i-- {
		index := h.Drop[i]
		if index >= legacy {
			item := entries[index]
			if err := z.archive.disk.Remove(item.Store, item.Folder, item.Name); err != nil {
				z.archiveFault = true
				continue
			}
			z.archive.records = slices.Delete(z.archive.records, index-legacy, index-legacy+1)
			continue
		}
		z.delivery.unsent = slices.Delete(z.delivery.unsent, index, index+1)
	}
	out["housekeeping"] = row{"dropped": len(h.Drop), "low": h.Low, "notices": len(h.Notices)}
	for _, n := range h.Notices {
		if note := z.bridgeNotice("disk-low", n.Text, n.To, n.To, "", "", false); note != nil && free != nil {
			note.privateNotice = &privateNotice{Reason: "disk-low", FreeMB: *free}
		}
	}
}

// A supplied observation can confirm at most one previously presented
// segment. Never synthesize a success from elapsed time or a list hint.
func (r *cycleRound) drain() {
	z := r.z
	rec := r.input.Receipt
	if to := z.outboxPeer(); to != "" {
		r.out["outbox_to"] = to
	}
	if rec == nil {
		return
	}
	r.out["delivery"] = row{"status": "ignored"}
	part, err := z.pendingPart(rec.ID)
	if err != nil || part.cursor.index != rec.Index {
		return
	}
	if r.sample.frame != nil && r.sample.who != part.to {
		return
	}
	q := zoneInput{Op: "drain", ID: rec.ID, Index: rec.Index, Delivery: []wxbridge.ChatEvidence{rec.Evidence}}
	d, err := z.deliveryEvent(q)
	if err != nil {
		return
	}
	r.out["delivery"] = d
	if d["status"] != "sent" {
		return
	}
	l := &z.loop
	if l.current != part.to {
		l.current = part.to
		l.cycle.Switched(z.now)
		_ = l.visits.Switched(z.now, part.to)
		return
	}
	// Only use the actual matching observation, never a later check.
	for i, c := range rec.Evidence.Checks {
		v := rec.Evidence
		v.Checks = v.Checks[:i+1]
		decision, e := z.wechat.CheckDelivery(part.to, part.text, part.kind == "file", v)
		if e != nil || decision.Status != "sent" {
			continue
		}
		if z.wechat.CommitAfterSend(part.to, c.After) {
			l.cycle.Refreshed(z.now)
			l.snapshot = nil
			l.screen = [32]byte{}
			r.out["committed"] = true
		}
		break
	}
}

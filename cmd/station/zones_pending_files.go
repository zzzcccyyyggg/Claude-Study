package main

import (
	"maps"
	"slices"
	"time"
	"wscompute/wxbridge"
)

// Replay preserves the old decisions, including receipts already confirmed.
// Before the first current event, screen every still-deliverable copy once.
// This includes inactive routes. Never submit a job or confirm a receipt here.
func (z *zoneSession) upgradePendingFiles() {
	selected := z.zoneRoute
	defer func() { z.zoneRoute = selected }()
	for _, key := range slices.Sorted(maps.Keys(z.routes)) {
		z.zoneRoute = z.routes[key]
		z.upgradeRouteFiles()
	}
}

func (z *zoneSession) upgradeRouteFiles() {
	invalid := func(f *labFile) bool {
		return f != nil && !wxbridge.EligibleOutput(wxbridge.Attachment{Name: f.Name, Data: f.Data})
	}
	var held []dispatchNote
	z.dispatch.notes = slices.DeleteFunc(z.dispatch.notes, func(n dispatchNote) bool {
		if n.file == nil || !invalid(n.attachment) {
			return false
		}
		if z.outputs != nil && n.file.ID != "" {
			if entry := z.outputs.entries[n.file.Name]; entry != nil && entry.fileID == n.file.ID {
				entry.state = "held"
			}
		}
		held = append(held, n)
		return true
	})
	for _, n := range held {
		z.holdOldFile(n.peer, n.member, n.agent, n.file.Name)
	}
	for _, id := range slices.Sorted(maps.Keys(z.turns)) {
		t := z.turns[id]
		if t == nil || t.decision == nil || t.decision.Status != "queued" || !invalid(t.output) {
			continue
		}
		name := t.output.Name
		t.output = nil
		t.decision.Status, t.decision.Reason = "held", "file-policy"
		t.stagedAt = time.Time{}
		if msg, ok := z.queue.PendingReply(id); ok {
			parts, _ := z.splitReply(msg.Text, t)
			if t.dispatch.cursor.index >= len(parts) {
				z.queue.Discard(id)
				z.discardTurn(id)
			}
		}
		z.holdOldFile(t.peer, t.member, t.agent, name)
	}
	// One-shot offers are checked again on /取. Retire entries that could
	// otherwise survive a new directory export as an invalid offered file.
	z.offers = slices.DeleteFunc(z.offers, func(a zoneOffer) bool {
		if wxbridge.EligibleOutput(a.file) {
			return false
		}
		z.retireMemberOffer(a)
		for _, t := range z.turns {
			if t.peer == a.peer && t.decision != nil && t.decision.Status == "offered" && t.decision.Name == a.file.Name {
				t.decision.Status, t.decision.Reason = "held", "file-policy"
			}
		}
		z.holdOldFile(a.peer, "", "", a.file.Name)
		return true
	})
}

func (z *zoneSession) holdOldFile(peer, member, agent, name string) {
	z.recordFile(peer, name, "held", false)
	to := peer
	if member != "" {
		to = z.wechat.PrimaryContact()
	}
	z.bridgeNotice("delivery-issue", "旧版待发附件未通过当前文件检查，已停止发送。", to, peer, member, agent, true)
}

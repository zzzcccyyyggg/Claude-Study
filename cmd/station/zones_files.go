package main

import (
	"context"
	"slices"
	"time"
	"wscompute/wxbridge"
)

// Retain only results from this work area, scoped to the original recipient.
type zoneOffer struct {
	multi      bool
	work, peer string
	file       wxbridge.Attachment
	at         time.Time
}

func (z *zoneSession) expireOffers() {
	for i, c := range z.claims {
		if c.retry != nil && !z.liveClaimSource(c) {
			z.claims[i].retry = nil
		}
	}
	z.claims = slices.DeleteFunc(z.claims, func(c claimReceipt) bool {
		if z.now.Sub(c.at) < 24*time.Hour {
			return false
		}
		z.retireOutputClaim(c)
		return true
	})
	z.offers = slices.DeleteFunc(z.offers, func(a zoneOffer) bool {
		if z.now.Sub(a.at) < 24*time.Hour {
			return false
		}
		z.retireMemberOffer(a)
		return true
	})
}

func (z *zoneSession) checkOutput(t *zoneTurn) {
	file := wxbridge.Attachment{Name: t.output.Name, Data: t.output.Data}
	d := z.outbound.Check(z.now, t.peer, "auto", file)
	z.archiveFileHold(t.peer, t.member, t.agent, t.id, d)
	if d.Name != "" && d.Status != "drop" {
		z.recordFile(t.peer, d.Name, d.Status, false)
	}
	t.decision = &d
	t.legacyOffer = z.legacyOutput
	t.output = nil
	switch d.Status {
	case "offered":
		z.expireOffers()
		if len(z.offers) >= 64 {
			z.retireMemberOffer(z.offers[0])
			z.offers = slices.Delete(z.offers, 0, 1)
		}
		z.offers = append(z.offers, zoneOffer{work: t.work, peer: t.peer, file: file, at: z.now, multi: t.members != nil})
	case "queued":
		f, ok := z.outbound.Take(z.now, t.peer, d.ID)
		if ok {
			t.output = &labFile{Name: f.Name, Data: f.Data}
			t.stagedAt = z.now
		}
	}
}

// Private file commands require no new agent turn or station job.
func (z *zoneSession) fileCommand(r wxbridge.Result) row {
	t := &zoneTurn{work: z.work, peer: r.Peer, member: r.Sender}
	if r.ReplyTo != t.peer || t.member != "" || !z.authorized(t) {
		return row{"action": "drop", "reason": "unavailable"}
	}
	if z.manager.AuthorizeFiles(z.comm, t.work) != nil {
		// No listing, filename, file decision or claim may be exposed
		// without a file grant. The private text path is still available.
		if !z.legacyV24 && r.Command == "get" && !z.storedFiles(t.peer) {
			return row{"action": "reply", "command": r.Command, "to": t.peer,
				"reason": "not-configured", "text": wxbridge.OutputFailure("", "not-configured", false)}
		}
		return row{"action": "drop", "reason": "unavailable"}
	}
	z.expireOffers()
	var own []wxbridge.Attachment
	var available []wxbridge.OfferInfo
	for _, a := range z.offers {
		if a.work == t.work && a.peer == t.peer {
			own = append(own, a.file)
			available = append(available, wxbridge.OfferInfo{Name: a.file.Name, Size: len(a.file.Data), Modified: a.at})
		}
	}
	want := r.Arg
	if r.Command == "files" {
		want = ""
	}
	var d wxbridge.FileDecision
	if z.outputs == nil && z.legacyOutput {
		d = z.getStationOffer(t.peer, want, own)
	} else {
		d, available = z.manualOutput(t.peer, want, own, available)
	}
	out := row{"action": "reply", "to": t.peer, "command": r.Command, "file": d}
	if !z.legacyCommands {
		if r.Command == "files" {
			out["text"] = z.fileJournals[t.peer].Text(z.now)
		} else if d.Reason == "claim-capacity" {
			out["text"] = "有文件尚未确认送达，请先确认，再重新领取。"
		} else if !z.legacyOutput && d.Status == "failed" {
			out["text"] = wxbridge.OutputFailure(d.Name, d.Reason, false)
			if d.Name != "" {
				z.recordFile(t.peer, d.Name, "failed", false)
			}
		} else if !z.legacyOutput && d.Status == "held" {
			out["text"] = wxbridge.OutputHeld(d)
			if d.Name != "" {
				z.recordFile(t.peer, d.Name, "held", false)
			}
		} else if d.Status == "failed" {
			out["text"] = "工作区文件暂时不可用，请稍后再取。"
		} else if want == "" {
			out["text"] = wxbridge.RecentFiles(z.now, available)
		} else if !z.legacyOutput && (d.Reason == "ambiguous" || d.Reason == "not-found") {
			out["text"] = wxbridge.OutputMiss(z.now, want, available)
		} else if z.outputs != nil && d.Reason == "ambiguous" {
			out["text"] = "有多个文件匹配，请提供完整且唯一的文件名。"
		} else if z.outputs != nil && d.Reason == "not-found" {
			out["text"] = "没有找到可领取的文件。"
		}
	}
	if d.Status == "queued" {
		if f, ok := z.outbound.Take(z.now, t.peer, d.ID); ok {
			out["attachment"] = &labFile{Name: f.Name, Data: f.Data}
			if !z.legacyCommands {
				out["receipt"] = z.registerClaim(t.peer, f.Name, d.ID)
				z.holdClaimSource(t.peer, f)
			}
			z.offers = slices.DeleteFunc(z.offers, func(a zoneOffer) bool {
				if a.work != t.work || a.peer != t.peer || a.file.Name != f.Name {
					return false
				}
				z.retireMemberOffer(a)
				return true
			})
		}
	}
	return out
}

// Merge single-use station offers and durable directory entries only after
// filtering by recipient. Resolve names before downloading any contents.
func (z *zoneSession) manualOutput(peer, want string, own []wxbridge.Attachment, available []wxbridge.OfferInfo) (wxbridge.FileDecision, []wxbridge.OfferInfo) {
	var names []string
	var err error
	if z.outputs != nil {
		names, err = z.visibleOutputs(peer)
	}
	failed := wxbridge.FileDecision{Peer: peer, Status: "failed", Reason: "fetch"}
	if err != nil {
		// A listing outage leaves the independent station offer channel
		// usable by exact name. Don't guess on a partial listing.
		for _, file := range own {
			if file.Name == want {
				return z.getStationOffer(peer, want, own), available
			}
		}
		if !z.legacyOutput {
			failed.Reason = z.outputCode(err, "list")
		}
		return failed, nil
	}
	for _, name := range names {
		f := z.outputs.entries[name].item
		available = append(available, wxbridge.OfferInfo{Name: name, Size: int(f.Size), Modified: time.Unix(0, f.MTimeNS)})
	}
	for _, file := range own {
		names = append(names, file.Name)
	}
	plan := wxbridge.PlanGet
	if z.legacyOutput {
		plan = wxbridge.PlanGetBeforeExtensions
	}
	d := plan(peer, want, names)
	if d.Status != "candidate" {
		return d, available
	}
	for _, file := range own {
		if file.Name == d.Name {
			if z.memberClaimFull(peer, d.Name) {
				return noClaimSpace(peer), available
			}
			return z.outbound.Check(z.now, peer, "get", file), available
		}
	}
	if z.outputs == nil {
		return failed, available
	}
	e := z.outputs.entries[d.Name]
	if e == nil {
		return failed, available
	}
	data, err := z.fetchOutput(context.Background(), peer, e)
	if err != nil {
		if !z.legacyOutput {
			failed.Name, failed.Reason = d.Name, z.outputCode(err, "fetch")
		}
		return failed, available
	}
	e.owners, e.fixed, e.legacyPending = z.outputOwners(e), true, false
	if z.outputs.poller.Remember(e.meta(), data) != nil {
		return failed, available
	}
	d = z.outbound.CheckDirectory(z.now, peer, "get", wxbridge.Attachment{Name: d.Name, Data: data}, z.outputs.fault == "stage")
	if d.Status == "failed" && e.state == "queued" {
		return d, available
	}
	z.archiveFileHold(peer, "", "", d.ID, d)
	e.state, e.fileID = d.Status, d.ID
	return d, available
}

// Stop advertising a batch offer that was claimed early or expired.
// A presented notice may already have a delivery in flight. Keep its ID
// and evidence stable until the caller acknowledges it.
func (z *zoneSession) retireMemberOffer(a zoneOffer) {
	// The original turn is gone after a cold import. Retire an unshown
	// one-use prompt by its exact linked ID, including single-file results.
	// Any remaining answer rows keep their file grant until acknowledged.
	z.dispatch.notes = slices.DeleteFunc(z.dispatch.notes, func(n dispatchNote) bool {
		return n.partial != nil && n.kind == "output" && n.nativeID == n.partial.tail &&
			n.peer == a.peer && n.to == a.peer && a.work == z.work && n.partial.Name == a.file.Name &&
			n.attachment == nil && !n.presented && !n.cursor.started && n.partial.SHA256 == digestFile(a.file.Data)
	})
	if !a.multi {
		return
	}
	legacy := "如需领取文件，请回复 /取 " + a.file.Name
	normal := wxbridge.FileDecision{Status: "offered", Name: a.file.Name, Size: len(a.file.Data), Reason: "manual"}
	text := wxbridge.OutputOffer(normal)
	normal.Reason = "confirmation"
	confirmed := wxbridge.OutputOffer(normal)
	z.dispatch.notes = slices.DeleteFunc(z.dispatch.notes, func(n dispatchNote) bool {
		return n.kind == "output" && (n.text == text || n.text == legacy || n.text == confirmed) && n.peer == a.peer && n.to == a.peer &&
			n.attachment == nil && !n.presented && !n.cursor.started
	})
	for _, t := range z.turns {
		if t.peer == a.peer && t.decision != nil && t.decision.Status == "offered" && t.decision.Name == a.file.Name {
			t.spentOffer = true
		}
	}
}
func (z *zoneSession) memberClaimFull(peer, name string) bool {
	return len(z.claims) >= 64 && slices.ContainsFunc(z.offers, func(a zoneOffer) bool {
		return a.multi && a.peer == peer && a.work == z.work && a.file.Name == name
	})
}
func noClaimSpace(peer string) wxbridge.FileDecision {
	return wxbridge.FileDecision{Status: "failed", Reason: "claim-capacity", Peer: peer}
}
func (z *zoneSession) getStationOffer(peer, want string, own []wxbridge.Attachment) wxbridge.FileDecision {
	d, file := wxbridge.PlanLegacyGet(peer, want, own)
	if d.Status != "candidate" {
		return d
	}
	if z.memberClaimFull(peer, file.Name) {
		return noClaimSpace(peer)
	}
	return z.outbound.Check(z.now, peer, "get", file)
}

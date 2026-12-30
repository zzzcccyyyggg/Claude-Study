package main

import (
	"context"
	"slices"
	"time"
	"wscompute/wxbridge"
)

// Retain only results from this work area, scoped to the original recipient.
type zoneOffer struct {
	work, peer string
	file       wxbridge.Attachment
	at         time.Time
}

func (z *zoneSession) expireOffers() {
	z.claims = slices.DeleteFunc(z.claims, func(c claimReceipt) bool { return z.now.Sub(c.at) >= 24*time.Hour })
	z.offers = slices.DeleteFunc(z.offers, func(a zoneOffer) bool { return z.now.Sub(a.at) >= 24*time.Hour })
}

func (z *zoneSession) checkOutput(t *zoneTurn) {
	file := wxbridge.Attachment{Name: t.output.Name, Data: t.output.Data}
	d := z.outbound.Check(z.now, t.peer, "auto", file)
	z.archiveFileHold(t.peer, t.member, t.agent, t.id, d)
	if d.Name != "" && d.Status != "drop" {
		z.recordFile(t.peer, d.Name, d.Status, false)
	}
	t.decision = &d
	t.output = nil
	switch d.Status {
	case "offered":
		z.expireOffers()
		if len(z.offers) >= 64 {
			z.offers = slices.Delete(z.offers, 0, 1)
		}
		z.offers = append(z.offers, zoneOffer{work: t.work, peer: t.peer, file: file, at: z.now})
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
	if r.ReplyTo != t.peer || t.member != "" || !z.authorized(t) || z.manager.AuthorizeFiles(z.comm, t.work) != nil {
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
	if z.outputs == nil {
		d = z.outbound.GetLegacy(z.now, t.peer, want, own)
	} else {
		d, available = z.manualOutput(t.peer, want, own, available)
	}
	out := row{"action": "reply", "to": t.peer, "command": r.Command, "file": d}
	if !z.legacyCommands {
		if r.Command == "files" {
			out["text"] = z.fileJournals[t.peer].Text(z.now)
		} else if d.Status == "failed" {
			out["text"] = "工作区文件暂时不可用，请稍后再取。"
		} else if want == "" {
			out["text"] = wxbridge.RecentFiles(z.now, available)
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
			}
			z.offers = slices.DeleteFunc(z.offers, func(a zoneOffer) bool {
				return a.work == t.work && a.peer == t.peer && a.file.Name == f.Name
			})
		}
	}
	return out
}

// Merge single-use station offers and durable directory entries only after
// filtering by recipient. Resolve names before downloading any contents.
func (z *zoneSession) manualOutput(peer, want string, own []wxbridge.Attachment, available []wxbridge.OfferInfo) (wxbridge.FileDecision, []wxbridge.OfferInfo) {
	names, err := z.visibleOutputs(peer)
	failed := wxbridge.FileDecision{Peer: peer, Status: "failed", Reason: "fetch"}
	if err != nil {
		// A listing outage leaves the independent station offer channel
		// usable by exact name. Don't guess on a partial listing.
		for _, file := range own {
			if file.Name == want {
				return z.outbound.GetLegacy(z.now, peer, want, own), available
			}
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
	d := wxbridge.PlanGet(peer, want, names)
	if d.Status != "candidate" {
		return d, available
	}
	for _, file := range own {
		if file.Name == d.Name {
			return z.outbound.Check(z.now, peer, "get", file), available
		}
	}
	e := z.outputs.entries[d.Name]
	if e == nil {
		return failed, available
	}
	data, err := z.fetchOutput(context.Background(), peer, e)
	if err != nil {
		return failed, available
	}
	e.owners, e.fixed, e.legacyPending = z.outputOwners(e), true, false
	if z.outputs.poller.Remember(e.meta(), data) != nil {
		return failed, available
	}
	d = z.outbound.Check(z.now, peer, "get", wxbridge.Attachment{Name: d.Name, Data: data})
	z.archiveFileHold(peer, "", "", d.ID, d)
	e.state, e.fileID = d.Status, d.ID
	return d, available
}

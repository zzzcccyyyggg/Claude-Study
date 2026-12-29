package main

import (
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
	d := z.outbound.Get(z.now, t.peer, want, own)
	out := row{"action": "reply", "to": t.peer, "command": r.Command, "file": d}
	if !z.legacyCommands {
		if r.Command == "files" {
			out["text"] = z.fileJournals[t.peer].Text(z.now)
		} else if want == "" {
			out["text"] = wxbridge.RecentFiles(z.now, available)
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

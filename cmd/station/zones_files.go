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
	z.offers = slices.DeleteFunc(z.offers, func(a zoneOffer) bool { return z.now.Sub(a.at) >= 24*time.Hour })
}

func (z *zoneSession) checkOutput(t *zoneTurn) {
	file := wxbridge.Attachment{Name: t.output.Name, Data: t.output.Data}
	d := z.outbound.Check(z.now, t.peer, "auto", file)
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
	for _, a := range z.offers {
		if a.work == t.work && a.peer == t.peer {
			own = append(own, a.file)
		}
	}
	want := r.Arg
	if r.Command == "files" {
		want = ""
	}
	d := z.outbound.Get(z.now, t.peer, want, own)
	out := row{"action": "reply", "to": t.peer, "command": r.Command, "file": d}
	if d.Status == "queued" {
		if f, ok := z.outbound.Take(z.now, t.peer, d.ID); ok {
			out["attachment"] = &labFile{Name: f.Name, Data: f.Data}
			z.offers = slices.DeleteFunc(z.offers, func(a zoneOffer) bool {
				return a.work == t.work && a.peer == t.peer && a.file.Name == f.Name
			})
		}
	}
	return out
}

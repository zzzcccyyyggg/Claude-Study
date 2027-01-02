package main

import (
	"slices"
	"strings"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

// A private query about a group is a private reply, not a message from
// a member. Remember the subject separately from the destination.
type replyRoute struct {
	GroupNotice  string `json:"group_notice,omitempty"`
	Subject      string `json:"subject,omitempty"`
	Self         string `json:"self,omitempty"`
	Agent        string `json:"agent,omitempty"`
	Files        bool   `json:"files,omitempty"`
	Unconfigured bool   `json:"unconfigured,omitempty"`
}

// The reference private parser supplies this bridge's group names to each
// registered contact. Only status/stop use this lookup. OCR approval remains
// a separate primary-only operation. External terminals retain their guard.
func (z *zoneSession) mayQueryGroup(r wxbridge.Result) bool {
	if z.legacyV24 || z.cli != nil {
		return r.ReplyTo == z.wechat.PrimaryContact()
	}
	if r.Sender != "" || (r.Command != "status" && r.Command != "stop") || r.Arg != r.Peer ||
		!z.manager.StoredPeer(z.comm, z.work, r.ReplyTo, "") {
		return false
	}
	for _, t := range z.wechat.DispatchTargets(r.Peer) {
		if t.Agent == r.Agent && t.Thread == r.Thread {
			rec, ok := z.chatRoutes().Get(z.comm)
			return ok && slices.ContainsFunc(rec.Groups, func(g workspace.Group) bool {
				return g.Name == r.Peer && g.Agent == r.Agent
			})
		}
	}
	return false
}

func (p replyRoute) allowed(rec workspace.Record, to string) bool {
	if p.GroupNotice != "" {
		link, ok := groupNoticeBinding(rec, to, p.Subject)
		return ok && p == link
	}
	if p.Subject == "" {
		return p.Self == "" && p.Agent == ""
	}
	return !p.Files && slices.ContainsFunc(rec.Contacts, func(c workspace.Contact) bool {
		return c.Name == to
	}) && slices.ContainsFunc(rec.Groups, func(g workspace.Group) bool {
		return g.Name == p.Subject && g.Self == p.Self && g.Agent == p.Agent
	})
}

func (z *zoneSession) replyAllowed(p *replyRoute, to string) bool {
	if p != nil && p.GroupNotice != "" {
		profile := z.manager.HostProfile()
		if !profile.Group || !profile.Private || z.wechat.PrimaryContact() != to {
			return false
		}
	}
	if p == nil || p.Subject == "" {
		return true
	}
	rec, ok := z.chatRoutes().Get(z.comm)
	return ok && p.allowed(rec, to)
}

// Queue the final rendered text, including terminal faults and actual file
// decisions. Commands with a forced flush have already admitted the batch.
// Forward acknowledgments, OCR and connection notices own separate paths.
func (z *zoneSession) queueDirectReply(r wxbridge.Result, out row) {
	if z.legacyV24 || (r.Action != "reply" && r.Action != "command") || out["action"] != "reply" ||
		r.Command == "pause" || r.Command == "confirm" || r.Command == "cancel" || r.Reason == "pending" ||
		z.connectionDown() {
		return
	}
	text, _ := out["text"].(string)
	to, _ := out["to"].(string)
	if text == "" || to == "" || to != r.ReplyTo || !z.chatRoutes().StoredPeer(z.comm, z.work, to, r.Sender) {
		return
	}
	link := &replyRoute{Files: r.Command == "get" && out["reason"] != "not-configured" || r.Command == "files"}
	agent := ""
	switch {
	case r.Peer != to:
		if !z.mayQueryGroup(r) {
			return
		}
		rec, ok := z.chatRoutes().Get(z.comm)
		if !ok {
			return
		}
		for _, g := range rec.Groups {
			if g.Name == r.Peer && g.Agent == r.Agent {
				link.Subject, link.Self, link.Agent = g.Name, g.Self, g.Agent
				break
			}
		}
		if link.Subject == "" {
			return
		}
	case r.Sender != "":
		if !strings.HasPrefix(text, r.Sender+"：") {
			return
		}
		agent = r.Agent
	}
	if n := z.bridgeNotice("reply", text, to, to, r.Sender, agent, link.Files); n != nil {
		n.reply = link
	}
}

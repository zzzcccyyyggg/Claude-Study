package main

import (
	"slices"
	"strings"

	"wscompute/wxbridge"
)

// The native drain consumes only id, to and text. Keep our authorization
// data outside sendq. Reloading a reply must never execute the command again.
type nativeTextReply struct {
	To          string                `json:"to"`
	Slot        string                `json:"slot"`
	Member      string                `json:"member,omitempty"`
	Agent       string                `json:"agent,omitempty"`
	SubjectSlot string                `json:"subject_slot,omitempty"`
	Route       replyRoute            `json:"route"`
	Missing     string                `json:"missing,omitempty"`
	Notice      *privateNotice        `json:"notice,omitempty"`
	Connection  *nativeConnectionText `json:"connection,omitempty"`
	SHA256      string                `json:"sha256"`
}

// A missing-file message is plain text on the wire. Require its offline
// index so that a lost binding cannot drop the file permission check.
const missingOutputMarker = "-offline-missing-42-"

func missingOutputID(id string) bool {
	return len(id) >= 24 && strings.HasPrefix(id[24:], missingOutputMarker)
}

func (z *zoneSession) missingOutputPrefix(peer, slot, name string) string {
	return digestFile(nativeJSON([]string{z.comm, z.work, peer, slot, name}))[:24] + missingOutputMarker
}

// The original wire row is a notice to a private contact, with no
// indication of the group owner. Never flatten one if its index is lost.
const groupNoticeMarker = "-offline-group-44-"

func groupNoticeID(id string) bool {
	return len(id) >= 24 && strings.HasPrefix(id[24:], groupNoticeMarker)
}

func (z *zoneSession) groupNoticePrefix(to, slot, subjectSlot, binding, text string) string {
	return digestFile(nativeJSON([]string{z.comm, z.work, to, slot, subjectSlot, binding, text}))[:24] + groupNoticeMarker
}

// Bind the indexed route and message together to catch accidental swaps.
// This is a consistency check only. Live grants are verified separately.
func (c nativeTextReply) digest(item nativeReply) string {
	c.SHA256 = ""
	return digestFile(nativeJSON([]any{c, item}))
}

func (z *zoneSession) nativeTextReply(meta *nativeIndex, peers map[string]wxbridge.PeerSlot, n dispatchNote, id string) (nativeReply, error) {
	if z.legacyV24 || n.partial != nil || n.attachment != nil || n.peer != n.to || nativeMarks(n.marks) != nil {
		return nativeReply{}, errNative
	}
	item := nativeReply{ID: id, To: n.to, Text: n.text}
	c := nativeTextReply{To: n.to, Slot: peers[n.to].Slot, Member: n.member, Agent: n.agent}
	if n.connectionText != nil {
		if n.kind != n.connectionText.Kind || n.file != nil || n.request != "" || n.reply != nil || n.privateNotice != nil ||
			n.groupHint != nil || n.unaddressed || n.nativePlainText || n.needsFiles || n.unverifiedGroupSender || n.blockedPrompt != "" {
			return nativeReply{}, errNative
		}
		c.Connection = n.connectionText
	} else if n.privateNotice != nil {
		if n.kind != n.privateNotice.kind() || n.file != nil || n.request != "" || n.reply != nil ||
			n.groupHint != nil || n.unaddressed || n.nativePlainText {
			return nativeReply{}, errNative
		}
		item.Kind, c.Route.Files, c.Notice = "notice", n.needsFiles, n.privateNotice
	} else if !z.legacyV41 && n.missingOutput() {
		c.Route.Files, c.Missing = true, n.file.Name
	} else {
		if n.file != nil || n.request != "" || n.reply == nil || n.needsFiles != n.reply.Files {
			return nativeReply{}, errNative
		}
		c.Route, c.SubjectSlot = *n.reply, peers[n.reply.Subject].Slot
		if c.Route.GroupNotice != "" {
			switch n.kind {
			case "restarted":
				item.Kind = "notice"
			case "mention-off-screen":
				// _tell without a kind is an ordinary wire message.
			default:
				return nativeReply{}, errNative
			}
		} else if n.kind != "reply" {
			return nativeReply{}, errNative
		}
	}
	c.SHA256 = c.digest(item)
	if !z.validTextReply(c, item, peers) {
		return nativeReply{}, errNative
	}
	if meta.Replies == nil {
		meta.Replies = make(map[string]nativeTextReply)
	}
	meta.Replies[id] = c
	return item, nil
}

func (z *zoneSession) validTextReply(c nativeTextReply, item nativeReply, peers map[string]wxbridge.PeerSlot) bool {
	to, ok := peers[c.To]
	if !ok || item.To == "" || item.To != c.To || c.Slot != to.Slot || item.Text == "" ||
		item.Target != "" || item.Times != nil || item.Media != "" || item.Path != "" || c.SHA256 != c.digest(item) ||
		!z.chatRoutes().StoredPeer(z.comm, z.work, c.To, c.Member) {
		return false
	}
	rec, ok := z.chatRoutes().Get(z.comm)
	if !ok || !c.Route.allowed(rec, c.To) {
		return false
	}
	if c.Connection != nil {
		return z.validConnectionText(c, item, to)
	}
	if c.Notice != nil {
		return z.validPrivateNotice(c, item, to)
	}
	if c.Route.GroupNotice != "" {
		group, found := peers[c.Route.Subject]
		return found && group.Group && group.Slot == c.SubjectSlot && to.Primary && !to.Group &&
			z.wechat.UniquePeerSlot(c.To) && z.wechat.UniquePeerSlot(group.Name) &&
			c.Member == "" && c.Agent == "" && c.Missing == "" &&
			strings.HasPrefix(item.ID, z.groupNoticePrefix(c.To, c.Slot, c.SubjectSlot, c.Route.GroupNotice, item.Text)) &&
			(item.Kind == "notice" && wxbridge.ValidGroupRestartText(group.Name, item.Text) ||
				item.Kind == "" && (item.Text == offscreenMentionText(group.Name) || item.Text == earlierMentionText(group.Name)))
	}
	if item.Kind != "" {
		return false
	}
	if c.Route.Unconfigured {
		return c.Route == (replyRoute{Unconfigured: true}) && !to.Group && c.Member == "" && c.Agent == "" &&
			c.SubjectSlot == "" && c.Missing == "" && item.Text == wxbridge.MentionListFailure("not-configured") &&
			z.fileChannelOff()
	}
	if c.Missing != "" {
		return !z.legacyV41 && !to.Group && c.Member == "" && c.Agent == "" && c.SubjectSlot == "" &&
			c.Route == (replyRoute{Files: true}) && z.storedFiles(c.To) &&
			strings.HasPrefix(item.ID, z.missingOutputPrefix(c.To, c.Slot, c.Missing)) &&
			(wxbridge.VisibleOutputName(c.Missing) || wxbridge.NestedMissingLabel(c.Missing)) &&
			item.Text == missingOutputText(c.Missing)
	}
	if to.Group {
		if c.Route != (replyRoute{}) || c.SubjectSlot != "" || c.Member == "" || c.Agent == "" || !strings.HasPrefix(item.Text, c.Member+"：") {
			return false
		}
		for _, g := range rec.Groups {
			if g.Name == c.To && g.Agent == c.Agent && g.Self != c.Member && slices.Contains(g.Members, c.Member) {
				return true
			}
		}
		return false
	}
	if c.Member != "" || c.Agent != "" || c.Route.Files && !z.storedFiles(c.To) {
		return false
	}
	if subject := c.Route.Subject; subject != "" {
		group, ok := peers[subject]
		return ok && group.Group && group.Slot == c.SubjectSlot && strings.HasPrefix(item.Text, "群「"+subject+"」：")
	}
	return c.SubjectSlot == ""
}

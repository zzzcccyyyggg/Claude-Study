package main

import (
	"slices"

	"wscompute/workspace"
)

// Bind the ordered primary contact, group (including its member list), and
// both endpoints. A changed owner or membership cancels the old notice.
func groupNoticeBinding(rec workspace.Record, to, subject string) (replyRoute, bool) {
	if to != "" && len(rec.Contacts) > 0 && rec.Contacts[0].Name == to {
		for _, group := range rec.Groups {
			if subject != "" && group.Name == subject {
				sum := digestFile(nativeJSON([]any{rec.ID, rec.Target, rec.Contacts[0], group}))
				return replyRoute{GroupNotice: sum, Subject: subject, Self: group.Self, Agent: group.Agent}, true
			}
		}
	}
	return replyRoute{}, false
}

func (z *zoneSession) privateGroupNotice(kind, text, admin string, link replyRoute) {
	// Preserve older messages if the imported queue is already full.
	if !z.reserveNotice(true) {
		return
	}
	if n := z.bridgeNotice(kind, text, admin, admin, "", "", false); n != nil {
		n.reply = &link
	}
}

func offscreenMentionText(group string) string {
	return "[群「" + group + "」] 有人 @ 了小号，但那句话已经被后面的消息顶出屏幕，没看到。要的话请他再 @ 一次"
}

func earlierMentionText(group string) string {
	return "群「" + group + "」的提醒已不在当前画面，请联系发言人再 @ 一次。"
}

// At the first new operation, pending v0.1.76 warnings become ordinary
// bound text. No need to infer a group by scanning a private message.
func (z *zoneSession) adoptOldMentions() bool {
	changed := false
	for _, r := range z.routes {
		for i := range r.dispatch.notes {
			n := &r.dispatch.notes[i]
			if n.oldMention == nil {
				continue
			}
			changed = true
			rec, ok := z.chatRoutes().Get(r.comm)
			if ok && n.oldMention.GroupNotice != "" && n.oldMention.allowed(rec, n.to) &&
				r.wechat.PrimaryContact() == n.to && r.wechat.UniquePeerSlot(n.to) && r.wechat.UniquePeerSlot(n.oldMention.Subject) {
				n.reply = n.oldMention
				n.oldMention = nil
			}
		}
		r.dispatch.notes = slices.DeleteFunc(r.dispatch.notes, func(n dispatchNote) bool { return n.oldMention != nil })
	}
	return changed
}

// The screen has no verified sender. A realignment warning concerns only
// the group selected by the mention and belongs to its current private admin.
func (z *zoneSession) notifyOffscreenMention(group string) {
	admin := z.wechat.PrimaryContact()
	if z.legacyMentionNotice {
		if n := z.bridgeNotice("mention-off-screen", earlierMentionText(group), admin, admin, "", "", false); n != nil {
			rec, _ := z.chatRoutes().Get(z.comm)
			link, _ := groupNoticeBinding(rec, admin, group)
			n.oldMention = &link
		}
		return
	}
	z.usedMentionNotice = true
	if admin == "" || !z.wechat.UniquePeerSlot(admin) || !z.wechat.UniquePeerSlot(group) ||
		!z.chatRoutes().StoredPeer(z.comm, z.work, admin, "") {
		return
	}
	rec, ok := z.chatRoutes().Get(z.comm)
	if !ok {
		return
	}
	link, ok := groupNoticeBinding(rec, admin, group)
	if ok && z.replyAllowed(&link, admin) {
		z.privateGroupNotice("mention-off-screen", offscreenMentionText(group), admin, link)
	}
}

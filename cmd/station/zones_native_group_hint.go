package main

import (
	"strings"

	"wscompute/wxbridge"
)

// Dispatcher._to_admin omits both target and kind. The index preserves
// the original scope; neither the caption nor the current queue head
// identifies who triggered a model error.
const groupHintMarker = "-offline-group-model-43-"

type nativeGroupHint struct {
	nativeGroupRoute
	Choice  wxbridge.ModelChoice `json:"choice"`
	Binding string               `json:"binding"`
}

func groupHintID(id string) bool {
	return len(id) >= 24 && strings.HasPrefix(id[24:], groupHintMarker)
}

func (h nativeGroupHint) idBinding() string {
	h.Binding = ""
	return groupHintMarker + digestFile(nativeJSON(h))[:24]
}

func (h nativeGroupHint) checksum(item nativeReply) string {
	h.Binding = ""
	return digestFile(nativeJSON([]any{h, item}))
}

// Capture both destinations on admission. Changing the primary contact
// during a turn must not redirect a subsequent private warning.
func (z *zoneSession) pinGroupHint(t *zoneTurn) *nativeGroupHint {
	if t.member == "" || t.choice.Model == "" || t.unverifiedGroupSender {
		return nil
	}
	return &nativeGroupHint{
		nativeGroupRoute: z.groupRoute(t.peer, t.member, t.agent, z.wechat.PrimaryContact(), archiveSlots(z.wechat.PeerSlots())),
		Choice:           t.choice,
	}
}

func (z *zoneSession) hintModelMatches(h *nativeGroupHint) bool {
	current, ok := z.wechat.ModelFor(h.Peer, h.Agent)
	return ok && current.Model != "" && current == h.Choice
}

func (z *zoneSession) groupHintCurrent(h *nativeGroupHint) bool {
	return z.hintModelMatches(h) && z.groupAdminThread(h.nativeGroupRoute, archiveSlots(z.wechat.PeerSlots())) != ""
}

func (z *zoneSession) groupHintThread(h nativeGroupHint, item nativeReply, slots map[string]wxbridge.PeerSlot) string {
	if z.legacyV42 || !groupHintID(item.ID) || !strings.HasPrefix(item.ID[24:], h.idBinding()) ||
		h.Binding != h.checksum(item) || item.To != h.To || item.Kind != "" || item.Target != "" ||
		item.Times != nil || item.Path != "" || item.Media != "" || !z.hintModelMatches(&h) {
		return ""
	}
	hint := h.Choice.HintText(h.Agent)
	if hint == "" || item.Text != "[群「"+h.Peer+"」的 "+h.Agent+"] "+strings.TrimPrefix(hint, "["+h.Agent+"] ") {
		return ""
	}
	return z.groupAdminThread(h.nativeGroupRoute, slots)
}

func (z *zoneSession) nativeHint(meta *nativeIndex, slots map[string]wxbridge.PeerSlot, n dispatchNote, allocate func(string) string) (nativeReply, error) {
	if n.groupHint == nil || n.kind != "model-hint" || n.attachment != nil || n.file != nil || n.reply != nil ||
		n.partial != nil || n.needsFiles || n.unverifiedGroupSender || n.unaddressed || n.nativePlainText ||
		n.marks != (wxbridge.TimingMarks{}) || n.waitingMinutes != 0 {
		return nativeReply{}, errNative
	}
	h := *n.groupHint
	if h.nativeGroupRoute != z.groupRoute(n.peer, n.member, n.agent, n.to, slots) {
		return nativeReply{}, errNative
	}
	id := n.nativeID
	if id == "" {
		binding := h.idBinding()
		id = allocate(digestFile([]byte(binding + "/" + n.id))[:24] + binding)
	}
	item := nativeReply{ID: id, Text: n.text, To: n.to}
	h.Binding = h.checksum(item)
	if thread := z.groupHintThread(h, item, slots); thread == "" || thread != n.thread {
		return nativeReply{}, errNative
	}
	if meta.GroupHints == nil {
		meta.GroupHints = make(map[string]nativeGroupHint)
	}
	meta.GroupHints[id] = h
	return item, nil
}

func (z *zoneSession) restoreGroupHint(h nativeGroupHint, item nativeReply, slots map[string]wxbridge.PeerSlot) error {
	thread := z.groupHintThread(h, item, slots)
	if thread == "" {
		return errNative
	}
	n := z.bridgeNotice("model-hint", item.Text, h.To, h.Peer, h.Member, h.Agent, false)
	if n == nil {
		return errNative
	}
	n.nativeID, n.thread, n.groupHint = item.ID, thread, &h
	return nil
}

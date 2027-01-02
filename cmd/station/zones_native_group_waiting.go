package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"wscompute/wxbridge"
)

// Dispatcher._to_admin writes only id, text and to. Reserve an opaque
// offline ID family so stripping the index cannot turn our bound message
// into an unrestricted private row. Original UUIDs have no such marker.
const groupWaitingMarker = "-offline-bound-39-"

func groupWaitingID(id string) bool {
	return len(id) >= 24 && strings.HasPrefix(id[24:], groupWaitingMarker)
}

// Admin messages carry neither the sender nor the original group on the
// wire. Both the group route and the private primary slot must still match.
type nativeGroupRoute struct {
	Comm   string `json:"comm"`
	Work   string `json:"work"`
	To     string `json:"to"`
	ToSlot string `json:"to_slot"`
	Peer   string `json:"peer"`
	Slot   string `json:"slot"`
	Self   string `json:"self"`
	Member string `json:"member"`
	Agent  string `json:"agent"`
}

type nativeGroupWaiting struct {
	nativeGroupRoute
	Minutes int    `json:"minutes"`
	Blocked string `json:"blocked,omitempty"`
	Request string `json:"request,omitempty"`
	Binding string `json:"binding"`
}

// Two different speakers can produce identical text and the same local
// queue counter. Their indexes must not be interchangeable. The active
// request can finish later, so only the immutable scope belongs in the ID.
func (w nativeGroupWaiting) idBinding() string {
	w.Binding, w.Request = "", ""
	return groupWaitingMarker + digestFile(nativeJSON(w))[:24]
}

// The checksum also covers the index fields, including a member who
// never appears in the original admin message. Check grants separately.
func (w nativeGroupWaiting) checksum(item nativeReply) string {
	w.Binding = ""
	return digestFile(nativeJSON([]any{w, item}))
}

func (z *zoneSession) waitingSelf(peer, agent, member string) string {
	rec, ok := z.chatRoutes().Get(z.comm)
	if !ok || member == "" || agent == "" {
		return ""
	}
	for _, g := range rec.Groups {
		if g.Name == peer && g.Agent == agent && g.Self != member && slices.Contains(g.Members, member) {
			return g.Self
		}
	}
	return ""
}

func (z *zoneSession) groupRoute(peer, member, agent, to string, slots map[string]wxbridge.PeerSlot) nativeGroupRoute {
	return nativeGroupRoute{
		Comm: z.comm, Work: z.work, To: to, ToSlot: slots[to].Slot,
		Peer: peer, Slot: slots[peer].Slot, Self: z.waitingSelf(peer, agent, member),
		Member: member, Agent: agent,
	}
}

func (z *zoneSession) groupAdminThread(w nativeGroupRoute, slots map[string]wxbridge.PeerSlot) string {
	to, peer := slots[w.To], slots[w.Peer]
	if w.Comm != z.comm || w.Work != z.work || w.To == "" || w.Peer == "" || w.Peer == w.To ||
		!to.Primary || to.Group || to.Slot != w.ToSlot || !peer.Group || peer.Slot != w.Slot ||
		!z.wechat.UniquePeerSlot(w.To) || !z.wechat.UniquePeerSlot(w.Peer) ||
		w.To != z.wechat.PrimaryContact() || w.Self == "" || w.Self != z.waitingSelf(w.Peer, w.Agent, w.Member) ||
		!z.manager.StoredPeer(z.comm, z.work, w.To, "") || !z.chatRoutes().StoredPeer(z.comm, z.work, w.Peer, w.Member) {
		return ""
	}
	for _, target := range z.wechat.DispatchTargets(w.Peer) {
		if target.Agent == w.Agent {
			return target.Thread
		}
	}
	return ""
}

func (z *zoneSession) waitingThread(w nativeGroupWaiting, item nativeReply, slots map[string]wxbridge.PeerSlot) string {
	if !groupWaitingID(item.ID) || !strings.HasPrefix(item.ID[24:], w.idBinding()) || w.Binding != w.checksum(item) ||
		item.To != w.To || item.Kind != "" || item.Target != "" || item.Times != nil || item.Path != "" || item.Media != "" {
		return ""
	}
	if w.Blocked != "" {
		label := blockedPromptLabel(w.Blocked)
		if w.Minutes != 0 || label == "" || item.Text != fmt.Sprintf("[群「%s」的 %s] %s", w.Peer, w.Agent, blockedPromptText(label, w.Peer)) {
			return ""
		}
	} else if w.Minutes < 3 || item.Text != fmt.Sprintf("[群「%s」的 %s] 还在处理（已 %d 分钟）", w.Peer, w.Agent, w.Minutes) {
		return ""
	}
	return z.groupAdminThread(w.nativeGroupRoute, slots)
}

func (z *zoneSession) nativeWaiting(meta *nativeIndex, slots map[string]wxbridge.PeerSlot, n dispatchNote, request string, allocate func(string) string) (nativeReply, error) {
	if n.attachment != nil || n.file != nil || n.reply != nil || n.partial != nil || n.needsFiles ||
		n.groupHint != nil || n.privateNotice != nil || n.connectionText != nil || (n.kind == "blocked") != (n.blockedPrompt != "") ||
		n.unverifiedGroupSender || n.unaddressed || n.nativePlainText || n.marks != (wxbridge.TimingMarks{}) {
		return nativeReply{}, errNative
	}
	w := nativeGroupWaiting{
		nativeGroupRoute: z.groupRoute(n.peer, n.member, n.agent, n.to, slots),
		Minutes:          n.waitingMinutes, Request: request, Blocked: n.blockedPrompt,
	}
	id := n.nativeID
	if id == "" {
		// Original Bridge._send_failed uses the first six characters
		// in its archive filename, so keep the common marker after them.
		binding := w.idBinding()
		id = allocate(digestFile([]byte(binding + "/" + n.id))[:24] + binding)
	}
	item := nativeReply{ID: id, To: n.to, Text: n.text}
	w.Binding = w.checksum(item)
	if thread := z.waitingThread(w, item, slots); thread == "" || thread != n.thread {
		return nativeReply{}, errNative
	}
	if meta.GroupWaiting == nil {
		meta.GroupWaiting = make(map[string]nativeGroupWaiting)
	}
	meta.GroupWaiting[id] = w
	return item, nil
}

func (z *zoneSession) restoreWaiting(w nativeGroupWaiting, item nativeReply, slots map[string]wxbridge.PeerSlot, heads map[string]*zoneTurn) error {
	thread := z.waitingThread(w, item, slots)
	if thread == "" {
		return errNative
	}
	// A reminder can outlive its turn. Only bind it to a live request if
	// the index names the exact still-submitted queue head.
	request := ""
	if w.Request != "" {
		t := heads[thread]
		if t == nil || t.nativeID != w.Request || t.peer != w.Peer || t.member != w.Member ||
			t.agent != w.Agent || t.work != z.work || z.unverifiedGroup(t) || !t.synthetic ||
			t.dispatch.sent.IsZero() || int64(w.Minutes) > int64(z.now.Sub(t.dispatch.sent)/time.Minute) {
			return errNative
		}
		request = t.id
	}
	kind := "waiting"
	if w.Blocked != "" {
		kind = "blocked"
	}
	n := z.bridgeNotice(kind, item.Text, w.To, w.Peer, w.Member, w.Agent, false)
	if n == nil {
		return errNative
	}
	n.nativeID, n.request, n.thread, n.waitingMinutes = item.ID, request, thread, w.Minutes
	n.blockedPrompt = w.Blocked
	return nil
}

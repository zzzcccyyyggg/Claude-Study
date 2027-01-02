package main

import (
	"strings"

	"wscompute/station"
	"wscompute/wxbridge"
)

// Bridge.housekeep and the file failure paths enqueue kind="notice".
// Keep the observation that generated the message, never infer a grant
// from text. A failed text referencing an unsent archive has no such tag.
type privateNotice struct {
	Reason string `json:"reason"`
	Name   string `json:"name,omitempty"`
	FreeMB int64  `json:"free_mb,omitempty"`
}

func (n *privateNotice) kind() string {
	if n.Reason == "disk-low" {
		return "disk-low"
	}
	return "delivery-issue"
}

const privateNoticeMarker = "-offline-private-notice-"

func privateNoticeID(id string) bool {
	return len(id) >= 24 && strings.HasPrefix(id[24:], privateNoticeMarker)
}

func (z *zoneSession) privateNoticePrefix(to, slot, agent, text string, n *privateNotice) string {
	return digestFile(nativeJSON([]any{z.comm, z.work, to, slot, agent, text, n}))[:24] + privateNoticeMarker
}

// Called only after the normal recipient, live slot and row checks. A
// notice has no file payload and cannot start a fetch or retry operation.
func (z *zoneSession) validPrivateNotice(c nativeTextReply, item nativeReply, to wxbridge.PeerSlot) bool {
	n := c.Notice
	if n == nil || to.Group || c.Member != "" || c.SubjectSlot != "" || c.Missing != "" ||
		item.Kind != "notice" || !z.wechat.UniquePeerSlot(c.To) ||
		!strings.HasPrefix(item.ID, z.privateNoticePrefix(c.To, c.Slot, c.Agent, item.Text, n)) {
		return false
	}
	switch n.Reason {
	case "disk-low":
		return c.Route == (replyRoute{}) && c.Agent == "" && n.Name == "" &&
			item.Text == wxbridge.DiskNoticeText(n.FreeMB)
	case "unsure", "missing", "error", "switch", "not-pasted", "not-sent":
		if c.Route != (replyRoute{Files: true}) || !z.storedFiles(c.To) || n.FreeMB != 0 ||
			!station.ValidSharedName(n.Name) || !wxbridge.VisibleOutputName(n.Name) || restrictedContent([]byte(n.Name)) {
			return false
		}
		result := wxbridge.DrainResult{Kind: "file", Reason: n.Reason, Notice: true}
		if item.Text != result.NoticeText(n.Name) {
			return false
		}
		if c.Agent == "" {
			return true
		}
		for _, target := range z.wechat.DispatchTargets(c.To) {
			if c.Agent == target.Agent {
				return true
			}
		}
	}
	return false
}

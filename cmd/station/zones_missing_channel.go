package main

import (
	"slices"
	"strings"
	"unicode"

	"wscompute/station"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

// A disabled transfer record alone is also consistent with revocation.
// Trust only a successful panel creation in this host's event stream.
// An ordinary native import never grants eligibility for future answers.
type missingChannelState struct {
	fresh          map[string]string // communication area -> original work area
	expected, used bool
}

func (z *zoneSession) rememberNewComm(id, work string) {
	if z.missingChannel.fresh == nil {
		z.missingChannel.fresh = make(map[string]string)
	}
	z.missingChannel.fresh[id] = work
}

// Reopening, removing or retiring the link makes an earlier hint stale.
// Revoke just marked notices. Similar text in another reply is unrelated.
func (z *zoneSession) forgetNewComm(id string) {
	for comm, work := range z.missingChannel.fresh {
		if comm == id || work == id {
			delete(z.missingChannel.fresh, comm)
		}
	}
	for _, r := range z.routes {
		if r.comm == id || r.work == id {
			r.dispatch.notes = slices.DeleteFunc(r.dispatch.notes, func(n dispatchNote) bool {
				return n.reply != nil && n.reply.Unconfigured
			})
		}
	}
}

func (z *zoneSession) fileChannelOff() bool {
	c, ok := z.manager.Get(z.comm)
	return ok && c.Target == z.work && z.manager.ValidTarget(z.comm) &&
		c.Xfer != nil && *c.Xfer == (workspace.Xfer{}) && !z.manager.StoredFileGrant(z.comm, z.work)
}

// Without a listing there is no evidence for abbreviated, encoded,
// nested or absolute paths. Require a literal relative reference and
// match the complete leaf against the bridge's named-output parser.
func explicitChannelFile(text string) bool {
	if !wxbridge.HasNamedOutput(text) || restrictedContent([]byte(text)) {
		return false
	}
	for _, word := range strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("()[]<>\"'\x60，。、；：！？（）「」『』《》", r)
	}) {
		name, ok := strings.CutPrefix(strings.TrimPrefix(word, "data/"), "transfer/out/")
		if !ok || strings.ContainsAny(name, "/\\%:") || !station.ValidSharedName(name) || wxbridge.RedactSensitive(name) {
			continue
		}
		// Keep the offline hint conservative even for a label without a
		// value. FindMentions also applies the bridge's protected-name policy.
		if slices.ContainsFunc([]string{"私钥", "密钥", "秘钥", "密码", "口令", "令牌", "凭据"}, func(label string) bool {
			return strings.Contains(name, label)
		}) {
			continue
		}
		if _, names := wxbridge.FindMentions(word, nil); len(names) == 1 && names[0] == name {
			return true
		}
	}
	return false
}

func (z *zoneSession) missingChannelNotice(t *zoneTurn, source string) {
	if z.replaying && !z.missingChannel.expected || z.missingChannel.fresh[z.comm] != t.work ||
		t.member != "" || t.withheld || t.work == "" || t.work != z.work || z.outputs != nil ||
		!z.authorized(t) || !z.fileChannelOff() || !explicitChannelFile(source) {
		return
	}
	if work, ok := z.manager.Get(t.work); !ok || !work.Components["files"] {
		return
	}
	text := wxbridge.MentionListFailure("not-configured")
	if n := z.bridgeNotice("reply", text, t.peer, t.peer, "", "", false); n != nil {
		n.reply = &replyRoute{Unconfigured: true}
		z.missingChannel.used = true
	}
}

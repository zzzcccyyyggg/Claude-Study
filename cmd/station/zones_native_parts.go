package main

import (
	"regexp"
	"slices"
	"strings"

	"wscompute/orca"
	"wscompute/wxbridge"
)

// The native queue has one entry per message and no separate sender.
// Keep the member and original numbering in the optional offline index.
type groupReplyPart struct {
	ID     string `json:"id"`
	Slot   string `json:"slot"`
	Peer   string `json:"peer"`
	Member string `json:"member"`
	Target string `json:"target"`
	Part   int    `json:"part"`
	Total  int    `json:"total"`
}

var numberedGroupReply = regexp.MustCompile(`^（([1-3])/([23])）：`)
var numberedMember = regexp.MustCompile(`（[0-9]+/[0-9]+）$`)

func groupReplyOwner(item nativeReply, members []string) (string, int, int, error) {
	owner, part, total := "", 0, 0
	for _, m := range members {
		rest, ok := strings.CutPrefix(item.Text, m)
		if !ok || m == "" {
			continue
		}
		if strings.HasPrefix(rest, "：") {
			// A label that itself ends in a segment number could take
			// over another member's pending reply after a roster change.
			if owner != "" || numberedMember.MatchString(m) {
				return "", 0, 0, errNative
			}
			owner = m
			continue
		}
		hit := numberedGroupReply.FindStringSubmatch(rest)
		if hit == nil {
			continue
		}
		if owner != "" || (item.Kind != "" && item.Kind != "answer") || item.Target == "" || hit[1] > hit[2] ||
			len([]rune(item.Text)) > orca.ReplyLimit || hit[1] != "1" && item.Times != nil {
			return "", 0, 0, errNative
		}
		owner, part, total = m, int(hit[1][0]-'0'), int(hit[2][0]-'0')
	}
	if owner == "" {
		return "", 0, 0, errNative
	}
	return owner, part, total, nil
}

// A queue can begin with a suffix. A gap or a changed recipient inside
// one pending answer is not a new independent message.
func (z *zoneSession) groupReplyParts(replies []nativeReply, peers []wxbridge.PeerSlot) (map[string]string, []groupReplyPart, error) {
	slots := map[string]string{}
	for _, p := range peers {
		if p.Group {
			slots[p.Name] = p.Slot
		}
	}
	rec, ok := z.chatRoutes().Get(z.comm)
	if !ok {
		return nil, nil, errNative
	}
	members := map[string][]string{}
	for _, g := range rec.Groups {
		members[g.Name] = g.Members
	}
	owners := map[string]string{}
	type destination struct{ peer, member, target string }
	open := map[destination]groupReplyPart{}
	seen := map[destination]bool{}
	var parts []groupReplyPart
	for _, v := range replies {
		slot, group := slots[v.To]
		if !group {
			continue
		}
		member, i, n, err := groupReplyOwner(v, members[v.To])
		if err != nil {
			return nil, nil, err
		}
		owners[v.ID] = member
		if i == 0 {
			continue
		}
		p := groupReplyPart{v.ID, slot, v.To, member, v.Target, i, n}
		key := destination{v.To, member, v.Target}
		if last, found := open[key]; found && (last.Total != n || last.Part+1 != i) || !found && seen[key] && i != 1 {
			return nil, nil, errNative
		}
		seen[key] = true
		if i == n {
			delete(open, key)
		} else {
			open[key] = p
		}
		parts = append(parts, p)
	}
	if len(open) > 0 {
		return nil, nil, errNative
	}
	return owners, parts, nil
}

func (z *zoneSession) checkedReplyOwners(rows []nativeReply, peers []wxbridge.PeerSlot, meta *nativeIndex) (map[string]string, error) {
	owners, parts, err := z.groupReplyParts(rows, peers)
	if err != nil || meta.Version != 0 && !slices.Equal(meta.Groups, parts) {
		return nil, errNative
	}
	return owners, nil
}

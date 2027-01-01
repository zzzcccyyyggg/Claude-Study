package main

import (
	"path"
	"regexp"
	"strings"
	"time"

	"wscompute/orca"
	"wscompute/wxbridge"
)

// Only completed text replies travel in a native outbox. The index supplies
// the original owner even after all delivery records have been acknowledged.
type nativeArchive struct {
	Slot     string    `json:"slot"`
	Peer     string    `json:"peer"`
	Member   string    `json:"member,omitempty"`
	Agent    string    `json:"agent"`
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Modified time.Time `json:"modified"`
	SHA256   string    `json:"sha256"`
}

func (m *nativeIndex) hasReply(t *zoneTurn, id string) bool {
	for _, a := range m.Archives {
		if a.Name == t.outboxName && a.Peer == t.peer && a.Member == t.member && a.Agent == t.agent && a.ID == id {
			return true
		}
	}
	return false
}

func archiveSlots(peers []wxbridge.PeerSlot) map[string]wxbridge.PeerSlot {
	slots := make(map[string]wxbridge.PeerSlot, len(peers))
	for _, p := range peers {
		slots[p.Name] = p
	}
	return slots
}

func (z *zoneSession) validReplyArchive(a nativeArchive, p wxbridge.PeerSlot) bool {
	if a.Peer == "" || p.Name != a.Peer || p.Slot != a.Slot || p.Group != (a.Member != "") ||
		!nativeID.MatchString(a.ID) || !hostTime(a.Modified) || a.Modified.After(z.now) ||
		path.Base(a.Name) != a.Name || !wxbridge.IsReplyArchive(peerPath(p, "outbox/"+a.Name)) ||
		!z.chatRoutes().StoredPeer(z.comm, z.work, a.Peer, a.Member) {
		return false
	}
	for _, t := range z.wechat.DispatchTargets(a.Peer) {
		if t.Agent == a.Agent && a.Agent != "" {
			return true
		}
	}
	return false
}

func (z *zoneSession) exportReplyArchives(tree wxbridge.BridgeTree, meta *nativeIndex) error {
	slots := archiveSlots(z.wechat.PeerSlots())
	for _, r := range z.archive.records {
		if r.item.Folder != "outbox" || r.needsFiles {
			continue
		}
		p := slots[r.peer]
		a := nativeArchive{Slot: p.Slot, Peer: r.peer, Member: r.member, Agent: r.agent, ID: r.id, Name: r.item.Name, Modified: r.item.Modified}
		if !z.validReplyArchive(a, p) {
			return errNative
		}
		raw, err := z.archive.disk.Read(r.item.Store, "outbox", a.Name)
		key := peerPath(p, "outbox/"+a.Name)
		if err != nil || tree[key] != nil || len(raw) == 0 || restrictedContent(raw) {
			return errNative
		}
		a.SHA256 = digestFile(raw)
		meta.Archives = append(meta.Archives, a)
		tree[key] = raw
		meta.ArchiveSerial = z.archive.serial
	}
	return nil
}

var archiveSuffix = regexp.MustCompile(`^答复全文 [0-9]+ 字，太长，上面是开头部分；全文存在通讯区里（outbox/([^/）]+)）$`)

func archiveNoticeName(text, agent, member string) string {
	prefix := "[" + agent + " 3/3] "
	if member != "" {
		prefix = member + "（3/3）："
	}
	tail, ok := strings.CutPrefix(text, prefix)
	if !ok {
		return ""
	}
	match := archiveSuffix.FindStringSubmatch(tail)
	if match == nil || !wxbridge.IsReplyArchive(nativeRoot+"outbox/"+match[1]) {
		return ""
	}
	return match[1]
}

// Raw native directories have no owner index. A file is recoverable only
// when a queued final segment in this peer's directory identifies it.
func (z *zoneSession) loadReplyArchives(tree wxbridge.BridgeTree, peers []wxbridge.PeerSlot, meta *nativeIndex) error {
	slots := archiveSlots(peers)
	links := map[string]dispatchNote{}
	for _, n := range z.dispatch.notes {
		if n.kind != "answer" {
			continue
		}
		name := archiveNoticeName(n.text, n.agent, n.member)
		if name == "" {
			continue
		}
		if _, ok := links[name]; ok {
			return errNative
		}
		links[name] = n
		if meta.Version != 0 {
			continue
		}
		p := slots[n.peer]
		key := peerPath(p, "outbox/"+name)
		// The raw tree does not carry a trustworthy modification time.
		a := nativeArchive{Slot: p.Slot, Peer: n.peer, Member: n.member, Agent: n.agent, ID: n.nativeID, Name: name, Modified: z.now, SHA256: digestFile(tree[key])}
		meta.Archives = append(meta.Archives, a)
		meta.ArchiveSerial++
	}
	if meta.ArchiveSerial < uint64(len(meta.Archives)) || meta.ArchiveSerial >= 1<<32 || len(meta.Archives) == 0 && meta.ArchiveSerial != 0 {
		return errNative
	}
	used := map[string]bool{}
	names := map[string]bool{}
	for _, a := range meta.Archives {
		p := slots[a.Peer]
		key := peerPath(p, "outbox/"+a.Name)
		raw := tree[key]
		if !z.validReplyArchive(a, p) || names[a.Name] || len(raw) == 0 || digestFile(raw) != a.SHA256 || orca.ScreenSensitive(string(raw)) {
			return errNative
		}
		if n, ok := links[a.Name]; ok {
			if n.peer != a.Peer || n.member != a.Member || n.agent != a.Agent || !matchesArchivedTail(n.text, a, string(raw)) {
				return errNative
			}
			delete(links, a.Name)
		}
		names[a.Name], used[key] = true, true
		if z.openReplyArchive() != nil {
			return errNative
		}
		item := wxbridge.ArchiveItem{Store: archiveLabel(a.Peer), Folder: "outbox", Name: a.Name, Kind: "file", Modified: a.Modified}
		if z.archive.disk.RestoreReply(item.Store, item.Name, raw, item.Modified) != nil {
			return errNative
		}
		z.archive.records = append(z.archive.records, archiveRecord{item: item, peer: a.Peer, member: a.Member, agent: a.Agent, id: a.ID})
	}
	if len(links) > 0 {
		return errNative
	}
	for key := range tree {
		if wxbridge.IsReplyArchive(key) && !used[key] {
			return errNative
		}
	}
	z.archive.serial = meta.ArchiveSerial
	return nil
}

func matchesArchivedTail(tail string, a nativeArchive, raw string) bool {
	final := func(parts []string, over bool) bool { return over && len(parts) > 0 && parts[len(parts)-1] == tail }
	if final(orca.SplitArchived(orca.StripProcess(raw), a.Agent, a.Member, a.Name)) {
		return true
	}
	// Revision 11 saved direct answers unchanged and removed a narrower
	// set of process lines from screen observations.
	if final(orca.SplitArchivedV11(raw, a.Agent, a.Member, a.Name)) {
		return true
	}
	old := orca.StripProcessV11(raw)
	return old != raw && final(orca.SplitArchivedV11(old, a.Agent, a.Member, a.Name))
}

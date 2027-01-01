package main

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"wscompute/wxbridge"
)

// Replay creates fresh scratch files. The index holds only metadata.
type bridgeArchive struct {
	disk    *wxbridge.ArchiveStore
	records []archiveRecord
	serial  uint64
}
type archiveRecord struct {
	groupHint               *nativeGroupHint
	reply                   *replyRoute
	to                      string
	item                    wxbridge.ArchiveItem
	peer, member, agent, id string
	index                   int
	needsFiles              bool
}

func (r archiveRecord) recipient() string {
	if r.to != "" {
		return r.to
	}
	return r.peer
}

func (a *bridgeArchive) close() {
	if a.disk != nil {
		_ = a.disk.Close()
	}
	*a = bridgeArchive{}
}
func (a *bridgeArchive) withdraw(withdrawn func(dispatchNote) bool) {
	a.records = slices.DeleteFunc(a.records, func(r archiveRecord) bool {
		if !withdrawn(dispatchNote{groupHint: r.groupHint, reply: r.reply, peer: r.peer, to: r.recipient(), member: r.member, agent: r.agent}) {
			return false
		}
		_ = a.disk.Remove(r.item.Store, r.item.Folder, r.item.Name)
		return true
	})
}

func (z *zoneSession) openReplyArchive() error {
	a := &z.archive
	if a.disk == nil {
		disk, e := wxbridge.NewArchiveStore(func() time.Time { return z.now })
		if e != nil {
			return e
		}
		a.disk = disk
	}
	return nil
}
func archiveLabel(peer string) string { return fmt.Sprintf("p%x", sha256.Sum256([]byte(peer))) }
func (z *zoneSession) archiveText(folder string, r archiveRecord, text string) string {
	a := &z.archive
	if z.openReplyArchive() != nil {
		z.archiveFault = true
		return ""
	}
	// Keep names stable across replay, including multiple failures in one second.
	a.serial++
	target := ""
	if folder != "unsent" && (r.agent == "claude" || r.agent == "codex") {
		target = r.agent + "-"
	}
	name := fmt.Sprintf("%s-%s%06x.txt", z.now.UTC().Format("20060102-150405"), target, uint64(z.allocation)<<32|a.serial)
	label := archiveLabel(r.recipient())
	r.item = wxbridge.ArchiveItem{Store: label, Folder: folder, Name: name, Kind: "file", Modified: z.now}
	if e := a.disk.WriteText(label, folder, name, text); e != nil {
		z.archiveFault = true
		return ""
	}
	a.records = append(a.records, r)
	return name
}

const heldMarker = "答复可能包含敏感信息，未投递。只记录拦截结果，不保留原文。"

func (z *zoneSession) archiveReply(t *zoneTurn, original string, withheld bool) {
	if z.legacyArchive {
		return
	}
	msg, ok := z.queue.PendingReply(t.id)
	if !ok {
		return
	}
	r := archiveRecord{id: msg.ID, peer: t.peer, member: t.member, agent: t.agent, needsFiles: t.output != nil || t.decision != nil}
	if t.withheld || withheld {
		if !z.legacyReply {
			t.withheld = true
		}
		z.archiveText("held", r, heldMarker)
		return
	}
	if _, over := z.splitReply(msg.Text, t); !over {
		return
	}
	if original == "" {
		original = msg.Text
	}
	if restrictedContent([]byte(original)) {
		z.archiveText("held", r, heldMarker)
		return
	}
	t.outboxName = z.archiveText("outbox", r, original)
}
func (z *zoneSession) archiveFileHold(peer, member, agent, id string, d wxbridge.FileDecision) {
	if !z.legacyArchive && d.Status == "held" && d.Reason == "secret" {
		z.archiveText("held", archiveRecord{id: id, peer: peer, member: member, agent: agent, needsFiles: true},
			"附件可能包含敏感信息，未投递。只记录拦截结果，不保留文件名和内容。")
	}
}

func (z *zoneSession) archiveAllowed(r archiveRecord) bool {
	if r.groupHint != nil && !z.groupHintCurrent(r.groupHint) {
		return false
	}
	if r.recipient() != r.peer && (r.recipient() != z.wechat.PrimaryContact() || !z.authorized(&zoneTurn{work: z.work, peer: r.recipient()})) {
		return false
	}
	return z.replyAllowed(r.reply, r.recipient()) && (!r.needsFiles || z.manager.AuthorizeFiles(z.comm, z.work) == nil) && z.authorized(&zoneTurn{work: z.work, peer: r.peer, member: r.member})
}
func (z *zoneSession) unsentCount() int {
	n := len(z.delivery.unsent)
	for _, r := range z.archive.records {
		if r.item.Folder == "unsent" && z.archiveAllowed(r) {
			n++
		}
	}
	return n
}

func (z *zoneSession) archivedUnsent(q zoneInput) (row, error) {
	for _, r := range z.archive.records {
		i := r.item
		if i.Folder == "unsent" && r.id == q.ID && r.index == q.Index && z.archiveAllowed(r) {
			b, e := z.archive.disk.Read(i.Store, i.Folder, i.Name)
			if e != nil {
				return nil, errNoTurn
			}
			return row{"action": "unsent", "id": r.id, "index": r.index, "text": string(b), "to": r.recipient()}, nil
		}
	}
	return nil, errNoTurn
}

// Only the local command stream can look up logical names.
func (z *zoneSession) archiveEvent(q zoneInput) (row, error) {
	if z.legacyArchive || z.replaying || !z.ingressReady() || z.wechat.Mode() != "auto" ||
		!reflect.DeepEqual(q, zoneInput{Op: q.Op, ID: q.ID, Mode: q.Mode}) ||
		(q.Op == "archive-read") != (q.ID != "") || q.Mode != "" && q.Mode != "held" && q.Mode != "outbox" && q.Mode != "unsent" {
		return nil, errNoTurn
	}
	entries := []row{}
	for _, r := range z.archive.records {
		i := r.item
		if q.Mode != "" && q.Mode != i.Folder || q.ID != "" && q.ID != i.Name || !z.archiveAllowed(r) {
			continue
		}
		entry := row{"name": i.Name, "folder": i.Folder, "to": r.recipient(), "id": r.id, "index": r.index, "modified": i.Modified.Unix()}
		if q.Op == "archive-read" {
			b, e := z.archive.disk.Read(i.Store, i.Folder, i.Name)
			if e != nil {
				return nil, errNoTurn
			}
			entry["action"], entry["text"] = q.Op, string(b)
			return entry, nil
		}
		entries = append(entries, entry)
	}
	if q.Op == "archive-read" {
		return nil, errNoTurn
	}
	return row{"action": q.Op, "comm": z.comm, "entries": entries}, nil
}

func (z *zoneSession) saveFailedPart(p drainPart, q zoneInput) string {
	if z.legacyArchive {
		d := &z.delivery
		if len(d.unsent) >= 64 {
			d.unsent = slices.Delete(d.unsent, 0, 1)
		}
		d.unsent = append(d.unsent, failedText{at: z.now, needsFiles: p.needsFiles, id: q.ID, index: q.Index, to: p.to, peer: p.peer, member: p.member, agent: p.agent, text: p.text})
		return ""
	}
	if restrictedContent([]byte(p.text)) {
		return ""
	}
	return z.archiveText("unsent", archiveRecord{groupHint: p.groupHint, reply: p.reply, to: p.to, id: q.ID, index: q.Index, peer: p.peer, member: p.member, agent: p.agent, needsFiles: p.needsFiles}, p.text)
}

func archiveNotice(text, name string) string {
	where := "全文也没能存下来"
	if name != "" {
		where = "全文存在通讯区的 unsent/" + name
	}
	return strings.Replace(text, "）。发 /桥", "），"+where+"。发 /桥", 1)
}

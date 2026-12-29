package wxbridge

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// These snapshots use roster names, not OCR titles or inferred matches.
// The caller supplies the authorized work/communication pair and identity.
func (b *Bridge) peerOwner(title string, group bool) *route {
	for _, p := range b.routes {
		if p.name == title && p.group() == group {
			return p
		}
	}
	return nil
}

func (q *batch) record(now time.Time, item peerBatchItem) {
	q.items = append(q.items, item)
	if len(q.items) == 1 || now.After(q.last) {
		q.last = now
	}
}

// The primary private contact owns group OCR confirmation. In the old
// format a null target selects the group's *current* target on confirmation.
func (b *Bridge) pendingOwner(p *route, record peerPendingRecord) *route {
	if p == nil || p.group() || !peerMessage(record.Text) {
		return nil
	}
	if record.Target != nil {
		if record.Sender != "" || record.Group != "" || !slices.Contains(p.targets, *record.Target) {
			return nil
		}
		return p
	}
	g := b.peerOwner(record.Group, true)
	if p != b.admin || g == nil || record.Sender == "" || g.self == record.Sender ||
		g.members[fold(record.Sender)] != record.Sender {
		return nil
	}
	body, ok := strings.CutPrefix(record.Text, record.Sender+"：")
	if !ok || strings.TrimSpace(body) == "" {
		return nil
	}
	return g
}

// LoadPending installs one pending.json snapshot. Only an explicit null or a
// valid expired record clears the slot. Import never handles message text.
func (b *Bridge) LoadPending(title string, group bool, now time.Time, raw []byte) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.peerOwner(title, group)
	if p == nil || len(raw) > peerJSONLimit {
		return false
	}
	if bytes.Equal(bytes.Trim(raw, " \r\t\n"), []byte("null")) {
		p.pending = nil
		return true
	}
	fields, ok := peerObject(raw)
	if !ok {
		return false
	}
	at, ok := peerTime(fields["at"])
	if !ok || at.After(now) {
		return false
	}
	item := peerPendingRecord{Text: peerString(fields["text"])}
	if string(fields["target"]) == "null" {
		if len(fields) != 5 {
			return false
		}
		item.Group, item.Sender = peerString(fields["group"]), peerString(fields["sender"])
	} else {
		if len(fields) != 3 {
			return false
		}
		target := peerString(fields["target"])
		item.Target = &target
	}
	source := b.pendingOwner(p, item)
	if source == nil {
		return false
	}
	deadline := at.Add(pendingTTL)
	if !now.Before(deadline) {
		p.pending = nil
		return true
	}
	target := source.current
	if item.Target != nil {
		target = *item.Target
	}
	p.pending = &confirmation{peer: source, target: target, text: item.Text, sender: item.Sender, until: deadline}
	return true
}

// ExportPending returns a detached pending.json document. Missing and
// expired confirmations encode as null without changing the live state.
func (b *Bridge) ExportPending(title string, group bool, now time.Time) ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.peerOwner(title, group)
	if p == nil {
		return nil, false
	}
	q := p.pending
	if q == nil || !now.Before(q.until) {
		return []byte("null"), true
	}
	at := q.until.Add(-pendingTTL)
	if at.Unix() < 0 || at.Year() > 9999 || at.After(now) {
		return nil, false
	}
	record := peerPendingRecord{Text: q.text, At: peerStamp(at)}
	if q.peer.group() {
		record.Group, record.Sender = q.peer.name, q.sender
	} else {
		record.Target = &q.target
	}
	if b.pendingOwner(p, record) != q.peer {
		return nil, false
	}
	raw, err := json.Marshal(record)
	return raw, err == nil
}

func (q *batch) allStaged() bool {
	return len(q.files) > 0 && len(q.staged) == len(q.files) && !slices.Contains(q.staged, false)
}

// ExportBatch encodes only the ordered names, captions and wall times.
// A legacy in-memory batch awaiting its first upload cannot be represented
// as a batch of already committed references.
func (b *Bridge) ExportBatch(title string, group bool) ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.peerOwner(title, group)
	if p == nil {
		return nil, false
	}
	q := p.batch
	if q == nil {
		return []byte("{}"), true
	}
	if group || !q.allStaged() || len(q.items) > peerItemLimit || q.start.Unix() < 0 || q.until.Unix() < 0 || q.last.Year() > 9999 {
		return nil, false
	}
	for _, item := range q.items {
		if item.Kind == "text" && (!slices.Contains(p.targets, item.Target) || !peerMessage(item.Text)) {
			return nil, false
		}
	}
	doc := peerBatchRecord{q.items, peerStamp(q.start), peerStamp(q.last), peerStamp(q.until)}
	raw, err := json.Marshal(doc)
	if err != nil || len(raw) > peerJSONLimit {
		return nil, false
	}
	return raw, true
}

// ExportBatchFiles returns detached byte snapshots in the same order as
// BatchNames. They belong to one authorized private chat. Repeated
// references are preserved and each returned slice is an independent copy.
func (b *Bridge) ExportBatchFiles(title string, group bool) ([]Attachment, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.peerOwner(title, group)
	if p == nil {
		return nil, false
	}
	if p.batch == nil {
		return []Attachment{}, true
	}
	if group || !p.batch.allStaged() {
		return nil, false
	}
	files := make([]Attachment, len(p.batch.files))
	for i, a := range p.batch.files {
		files[i] = Attachment{Name: a.Name, Data: bytes.Clone(a.Data)}
	}
	return files, true
}

// LoadBatch restores references to an already committed, caller-authorized
// inbox. Files must match the ordered names exactly, including duplicates.
// It neither uploads files nor advances the timer or the current agent.
func (b *Bridge) LoadBatch(title string, group bool, raw []byte, files []Attachment) bool {
	return b.loadBatch(title, group, raw, files, nil)
}

// LoadBatchAt additionally bounds observations by the importing session's
// clock. A deadline may still be pending, but an upload cannot be in the
// future. Loading a past deadline does not itself dispatch any messages.
func (b *Bridge) LoadBatchAt(peer string, group bool, raw []byte, files []Attachment, now time.Time) bool {
	return b.loadBatch(peer, group, raw, files, &now)
}

func (b *Bridge) loadBatch(title string, group bool, raw []byte, files []Attachment, now *time.Time) bool {
	q, names, ok := decodePeerBatch(raw)
	if !ok || len(names) != len(files) || group && q != nil {
		return false
	}
	// decodePeerBatch already requires start <= last.
	if now != nil && q != nil && q.last.After(*now) {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.peerOwner(title, group)
	if p == nil {
		return false
	}
	if q == nil {
		p.batch = nil
		return true
	}
	for _, item := range q.items {
		if item.Kind == "text" && !slices.Contains(p.targets, item.Target) {
			return false
		}
	}
	previous := make(map[string][]byte)
	for i, a := range files {
		if a.Name != names[i] || len(a.Data) == 0 || len(a.Data) > 20<<20 {
			return false
		}
		if prior, ok := previous[a.Name]; ok {
			if !bytes.Equal(prior, a.Data) {
				return false
			}
		} else {
			if check := CheckInbound(time.Time{}, 0, a); check.Reason != "" {
				return false
			}
			if old, ok := b.names[a.Name]; ok && old != sha256.Sum256(a.Data) {
				return false
			}
			previous[a.Name] = a.Data
		}
		q.files = append(q.files, Attachment{Name: a.Name, Data: bytes.Clone(a.Data)})
		q.staged = append(q.staged, true)
	}
	p.batch = q
	return true
}

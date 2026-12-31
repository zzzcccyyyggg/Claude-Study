package main

import "time"

type panelDownloadRequest struct {
	Peer string `json:"peer"`
	ID   string `json:"id,omitempty"`
}

// Caller holds p.mu. Reuse the existing pending receipts. Do not issue
// another /取, run a poll, stage a file or add a read to the journal.
func (p *localPanel) download(q panelDownloadRequest) (row, bool) {
	z := p.z
	if z.zoneRoute == nil || z.wechat == nil || z.wechat.PrimaryContact() != q.Peer ||
		!z.ingressReady() || !z.authorized(&zoneTurn{work: z.work, peer: q.Peer}) ||
		z.manager.AuthorizeFiles(z.comm, z.work) != nil {
		return nil, false
	}
	items := []row{}
	var found row
	add := func(id, kind string, file labFile, parts []string, index int) {
		item := row{"id": id, "kind": kind, "name": file.Name, "size": len(file.Data)}
		if q.ID == "" {
			items = append(items, item)
		} else if id == q.ID {
			item["to"], item["attachment"] = q.Peer, file
			item["parts"], item["index"] = parts, index
			found = item
		}
	}
	// A ZIP has already been handed to this contact. The retry source is
	// its only private copy. Never look up a newer file of the same name.
	for _, c := range z.claims {
		if c.peer != q.Peer || !z.liveClaimSource(c) || c.retry.multi || z.now.Sub(c.at) >= 24*time.Hour ||
			!validNativeOutputName("ZIP打包", c.name) {
			continue
		}
		add(c.id, "zip", labFile{Name: c.name, Data: c.retry.file.Data}, []string{}, c.cursor.index)
	}
	// CSV goes directly into the reply. Do not expose it until the bridge
	// has presented that exact private turn at the head of the queue.
	if msg, ok := z.nextReply(); ok {
		part, err := z.pendingPart(msg.ID)
		t := part.turn
		if err == nil && t != nil && t.peer == q.Peer && t.member == "" && t.stationTask == "表格查询" &&
			t.output != nil && t.decision != nil && t.decision.Status == "queued" && !staleTurnFile(t, z.now) &&
			t.output.Name == t.decision.Name && len(t.output.Data) == t.decision.Size &&
			validNativeOutputName(t.stationTask, t.output.Name) {
			parts, _ := z.splitReply(msg.Text, t)
			add(msg.ID, "csv", *t.output, parts[part.cursor.index:], part.cursor.index)
		}
	}
	if q.ID == "" {
		return row{"items": items}, true
	}
	return found, found != nil
}

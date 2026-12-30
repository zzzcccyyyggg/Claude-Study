package main

import (
	"strings"
	"wscompute/wxbridge"
)

// The dispatcher has already removed the request from the agent's queue.
// Only the reply segments and unscanned files exist in the deployed tree.
// Keep their association in the offline index, never in the sendq rows.
type nativeFinal struct {
	Slot   string       `json:"slot"`
	Thread string       `json:"thread"`
	Text   string       `json:"text"`
	Start  int          `json:"start"`
	Count  int          `json:"count"`
	Result nativeResult `json:"result"`
}

func (z *zoneSession) finalBinding(f nativeFinal, items []nativeReply) string {
	f.Result.Binding = ""
	return digestFile(nativeJSON([]any{"unscanned-v1", z.comm, z.work, f, items}))
}

func (v *nativeTimes) marks() (wxbridge.TimingMarks, error) {
	var m wxbridge.TimingMarks
	if v == nil {
		return m, nil
	}
	var ok bool
	if m.Seen, ok = wxbridge.NativeTime(v.Seen); !ok {
		return m, errNative
	}
	if m.Queued, ok = wxbridge.NativeTime(v.Queued); !ok {
		return m, errNative
	}
	if m.Started, ok = wxbridge.NativeTime(v.Started); !ok {
		return m, errNative
	}
	m.Early = v.Early
	return m, nil
}

func (z *zoneSession) checkFinal(tree wxbridge.BridgeTree, meta *nativeIndex, t *zoneTurn, p wxbridge.PeerSlot, f nativeFinal, rows []nativeReply, start int) error {
	if start != f.Start || f.Count < 1 || f.Count > 3 || f.Count > len(rows)-start ||
		t.work != z.work || t.peer != p.Name || p.Group || p.Slot != f.Slot || t.member != "" || !z.storedFiles(t.peer) ||
		f.Thread == "" || t.thread != f.Thread || strings.TrimSpace(f.Text) == "" || restrictedContent([]byte(f.Text)) ||
		len(f.Result.Files) == 0 || !f.Result.validSummary() {
		return errNative
	}
	matched := false
	for _, target := range z.wechat.DispatchTargets(t.peer) {
		if target.Thread == f.Thread && target.Agent == t.agent {
			matched = true
			break
		}
	}
	parts, truncated := z.splitReply(f.Text, t)
	if !matched || truncated || len(parts) != f.Count {
		return errNative
	}
	items := rows[start : start+f.Count]
	for i, item := range items {
		if !nativeID.MatchString(item.ID) || item.To != p.Name || item.Target != t.agent || item.Kind != "" ||
			item.Text != parts[i] || item.Path != "" || item.Media != "" || i > 0 && item.Times != nil {
			return errNative
		}
	}
	m, e := items[0].Times.marks()
	if e != nil || items[0].Times != nil && m.Queued.IsZero() || m.Seen.After(m.Queued) || m.Queued.After(z.now) ||
		!m.Started.IsZero() && m.Started.Before(m.Queued) || f.Result.Binding != z.finalBinding(f, items) {
		return errNative
	}
	since := m.Started
	if since.IsZero() {
		since = m.Queued
	}
	return z.checkResultFiles(tree, meta, &f.Result, since)
}

func (z *zoneSession) storeFinal(tree wxbridge.BridgeTree, meta *nativeIndex, t *zoneTurn, p wxbridge.PeerSlot, rows []nativeReply, start int) error {
	r, ok := z.queue.PendingReply(t.id)
	if !ok || r.Kind != "answer" || t.stationReceipt == "" || t.dispatch.failure != "" || t.spentOffer || t.job != nil ||
		t.upload != nil || t.guest != nil || t.deferred != nil || t.outboxName != "" || t.dispatch.cursor.index != 0 {
		return errNative
	}
	parts, _ := z.splitReply(r.Text, t)
	f := nativeFinal{Slot: p.Slot, Thread: t.thread, Text: r.Text, Start: start, Count: len(parts),
		Result: nativeResult{Source: t.stationSource, Answer: t.stationReceipt, Task: t.stationTask, Slot: t.stationSlot, Batch: t.members != nil}}
	if len(parts) > len(rows)-start || z.copyResultFiles(tree, t, &f.Result) != nil {
		return errNative
	}
	f.Result.Binding = z.finalBinding(f, rows[start:start+f.Count])
	if err := z.checkFinal(tree, meta, t, p, f, rows, start); err != nil {
		return err
	}
	if meta.Finals == nil {
		meta.Finals = make(map[string]nativeFinal)
	}
	meta.Finals[rows[start].ID] = f
	return nil
}

func (z *zoneSession) restoreFinal(tree wxbridge.BridgeTree, meta *nativeIndex, peers []wxbridge.PeerSlot, f nativeFinal, rows []nativeReply, start int) error {
	item := rows[start]
	var p wxbridge.PeerSlot
	for _, v := range peers {
		if v.Name == item.To {
			p = v
			break
		}
	}
	t := &zoneTurn{work: z.work, peer: item.To, thread: f.Thread, agent: item.Target}
	if e := z.checkFinal(tree, meta, t, p, f, rows, start); e != nil {
		return e
	}
	reply, e := z.queue.RestoreCompleted(t.work, t.thread, t.agent, f.Text)
	if e != nil {
		return errNative
	}
	t.id, t.session = reply.RequestID, reply.Session
	t.dispatch.carried, _ = item.Times.marks()
	t.dispatch.completed = z.dispatch.next()
	for _, row := range rows[start : start+f.Count] {
		t.finalIDs = append(t.finalIDs, row.ID)
	}
	r := &f.Result
	t.stationReceipt, t.stationSlot, t.stationTask, t.stationSource = r.Answer, r.Slot, r.Task, r.Source
	if e := z.installResultFiles(tree, t, r, true); e != nil {
		return e
	}
	if z.turns == nil {
		z.turns = make(map[string]*zoneTurn)
	}
	z.turns[t.id] = t
	return nil
}

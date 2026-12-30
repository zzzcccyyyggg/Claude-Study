package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"wscompute/orca"
	"wscompute/wxbridge"
)

// Read back through the same list and digest-checked download path as
// station results. Never accept a new version under an old recipient list.
func (z *zoneSession) listOutputs(ctx context.Context) ([]orca.FileMeta, error) {
	d := z.outputs
	if d.fault == "list" {
		return nil, errNoTurn
	}
	items, err := z.outputClient().List(ctx, "out")
	if err != nil || len(items) != len(d.entries) {
		return nil, errNoTurn
	}
	var result []orca.FileMeta
	for _, item := range items {
		e := d.entries[item.Name]
		if e == nil || e.item != item {
			return nil, errNoTurn
		}
		result = append(result, e.meta())
	}
	return result, nil
}

func (z *zoneSession) fetchOutput(ctx context.Context, peer string, e *outputEntry) ([]byte, error) {
	if z.outputs.fault == "fetch" || !z.authorized(&zoneTurn{work: z.work, peer: peer}) || !slices.Contains(z.outputOwners(e), peer) {
		return nil, errNoTurn
	}
	return z.outputClient().GetVerified(ctx, e.item, e.digest)
}

func (z *zoneSession) pollOutputs(ctx context.Context) {
	// Explicit polls and clock advances share the bridge's connection.
	// Do not consume a fetch retry while no download can be attempted.
	if z.connectionDown() {
		return
	}
	d := z.outputs
	if !d.poller.Due(z.now) {
		return
	}
	var items []orca.FileMeta
	code := ""
	if z.manager.AuthorizeFiles(z.comm, z.work) != nil {
		code = "not-configured"
	} else {
		var err error
		items, err = z.listOutputs(ctx)
		if err != nil {
			code = "list"
		}
	}
	r := d.poller.Poll(z.now, items, code)
	d.last = r
	if r.Baseline {
		d.started = true
	}
	for _, meta := range r.Ready {
		e := d.entries[meta.Name]
		if e.state == "revoked" {
			_ = d.poller.Skip(meta)
			continue
		}
		owners := z.outputOwners(e)
		// Preserve the stable candidate set, including throughout fetch retries.
		e.owners, e.fixed, e.legacyPending = owners, true, false
		if len(owners) == 0 {
			e.state = "unclaimed"
			_ = d.poller.Skip(meta)
			continue
		}
		if !z.outputSpace(len(owners), meta.Size) {
			e.state = "waiting"
			continue
		}
		if len(owners) > 1 {
			_ = d.poller.Skip(meta)
			e.state = "ambiguous"
			for _, peer := range owners {
				z.outputNote("", wxbridge.FileDecision{Peer: peer, Name: meta.Name, Status: "ambiguous"}, "多位联系人同时使用工作区，未自动发送「"+meta.Name+"」。需要时请发 /取 "+meta.Name, nil)
			}
			continue
		}
		peer := owners[0]
		data, err := z.fetchOutput(ctx, peer, e)
		failure := ""
		if err != nil {
			failure = "fetch"
		}
		result, err := d.poller.Finish(meta, data, failure)
		if err != nil {
			e.state = "failed"
			continue
		}
		e.state = result.Action
		switch result.Action {
		case "new":
			z.sendOutput("", peer, e, data, "auto")
		case "failed":
			z.outputFailure("", peer, meta.Name)
		}
	}
}

func (z *zoneSession) outputSpace(n int, size int64) bool {
	if len(z.dispatch.notes)+n > 256 {
		return false
	}
	for _, note := range z.dispatch.notes {
		if note.attachment != nil {
			size += int64(len(note.attachment.Data))
		}
	}
	return size <= 2<<20
}

func (z *zoneSession) outputNote(request string, decision wxbridge.FileDecision, text string, f *labFile) {
	if !z.outputSpace(1, 0) {
		return
	}
	seq := z.dispatch.next()
	peer := decision.Peer
	note := dispatchNote{serial: seq, id: fmt.Sprintf("notice-out-%x-%x", z.allocation, seq), request: request, kind: "output", to: peer, peer: peer, text: text, file: &decision, attachment: f}
	if f != nil {
		note.stagedAt = z.now
	}
	z.dispatch.notes = append(z.dispatch.notes, note)
	status := decision.Status
	if decision.Reason == "not-found" {
		status = "not-found"
	}
	if decision.Name != "" {
		z.recordFile(peer, decision.Name, status, false)
	}
}
func (z *zoneSession) outputFailure(id, peer, name string) {
	z.outputNote(id, wxbridge.FileDecision{Peer: peer, Name: name, Status: "failed"}, "暂时无法下载「"+name+"」，请稍后发 /取 "+name, nil)
}

func (z *zoneSession) sendOutput(id, peer string, e *outputEntry, data []byte, how string) {
	name := e.item.Name
	file := wxbridge.Attachment{Name: name, Data: data}
	var d wxbridge.FileDecision
	if how == "auto" && !z.legacyReply {
		d = z.outbound.CheckPolled(z.now, peer, file)
	} else {
		d = z.outbound.Check(z.now, peer, how, file)
	}
	e.state = d.Status
	switch d.Status {
	case "queued":
		e.fileID = d.ID
		if f, ok := z.outbound.Take(z.now, peer, d.ID); ok {
			z.outputNote(id, d, "", &labFile{Name: f.Name, Data: f.Data})
		}
	case "offered":
		z.outputNote(id, d, "如需领取文件，请回复 /取 "+name, nil)
	case "held":
		z.archiveFileHold(peer, "", "", id, d)
		z.outputNote(id, d, "文件未通过检查，已暂缓发送。", nil)
	case "drop":
		e.state = d.Reason
	}
}

// A delayed confirmation for a previous version must not mark a
// same-name replacement as delivered.
func (z *zoneSession) confirmOutput(name, id string) {
	if z.outputs != nil && id != "" {
		if e := z.outputs.entries[name]; e != nil && e.fileID == id {
			e.state = "sent"
		}
	}
}

func (z *zoneSession) visibleOutputs(peer string) ([]string, error) {
	items, err := z.listOutputs(context.Background())
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, item := range items {
		e := z.outputs.entries[item.Name]
		if slices.Contains(z.outputOwners(e), peer) {
			names = append(names, item.Name)
		}
	}
	return names, nil
}

// The direct act shortcut starts and ends a turn at the same simulated
// instant. Queuing, waiting for a connection and cancelled unsent turns
// must never make a contact the owner of a file.
func (z *zoneSession) finishActivity(t *zoneTurn, answered bool) {
	if t == nil {
		return
	}
	if t.dispatch.sent.IsZero() {
		if !answered {
			return
		}
		z.activity.Start(t.peer, t.thread, z.now)
	}
	z.activity.End(t.peer, t.thread, z.now)
	// Groups keep their own activity history but never receive files.
	if t.member != "" || !answered || z.outputs == nil {
		return
	}
	reply, ok := z.queue.PendingReply(t.id)
	if !ok || !wxbridge.WantsFiles(reply.Text) {
		return
	}
	names, err := z.visibleOutputs(t.peer)
	if err != nil {
		if wxbridge.HasNamedOutput(reply.Text) {
			z.outputNote(t.id, wxbridge.FileDecision{Peer: t.peer, Status: "failed"}, "未能读取工作区文件，请稍后发 /取 文件名。", nil)
		}
		return
	}
	for _, d := range wxbridge.PlanMentions(t.peer, reply.Text, names) {
		switch {
		case d.Status == "candidate":
			e := z.outputs.entries[d.Name]
			if !z.outputSpace(1, e.item.Size) {
				continue
			}
			data, err := z.fetchOutput(context.Background(), t.peer, e)
			if err != nil {
				z.outputFailure(t.id, t.peer, d.Name)
				continue
			}
			e.owners, e.fixed, e.legacyPending = z.outputOwners(e), true, false
			_ = z.outputs.poller.Remember(e.meta(), data)
			z.sendOutput(t.id, t.peer, e, data, "mention")
		case d.Reason == "many":
			z.outputNote(t.id, d, "答复提到多份文件，请用 /取 文件名单独领取。\n"+strings.Join(d.Choices, "\n"), nil)
		case d.Reason == "not-found" && wxbridge.VisibleOutputName(d.Name):
			z.outputNote(t.id, d, "在可领取的文件中没找到「"+d.Name+"」。", nil)
		case d.Status == "held":
			z.outputNote(t.id, d, "文件名未通过检查。", nil)
		}
	}
}

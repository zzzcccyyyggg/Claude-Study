package main

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"wscompute/orca"
	"wscompute/wxbridge"
	"wscompute/xfer"
)

// Read back through the same list and digest-checked download path as
// station results. Never accept a new version under an old recipient list.
func (z *zoneSession) listOutputs(ctx context.Context) ([]orca.FileMeta, error) {
	d := z.outputs
	if d.fault == "list" {
		return nil, errNoTurn
	}
	if code, ok := strings.CutPrefix(d.fault, "list:"); ok {
		return nil, xfer.Error(code)
	}
	items, err := z.outputClient().List(ctx, "out")
	if err != nil {
		return nil, err
	}
	if len(items) != len(d.entries) {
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
	if !z.authorized(&zoneTurn{work: z.work, peer: peer}) {
		return nil, errNoTurn
	}
	return z.readPublishedOutput(ctx, peer, e)
}

// The regular /取 and answer paths require authorized (including auto
// mode). Only a timed scan with verified candidates may stage while paused.
func (z *zoneSession) readPublishedOutput(ctx context.Context, peer string, e *outputEntry) ([]byte, error) {
	if z.outputs.fault == "fetch" || !slices.Contains(z.outputOwners(e), peer) {
		return nil, errNoTurn
	}
	if transferFailureCode(z.outputs.fault) {
		return nil, xfer.Error(z.outputs.fault)
	}
	return z.outputClient().GetVerified(ctx, e.item, e.digest)
}

func (z *zoneSession) pausedOutputCandidates() map[string][]string {
	d := z.outputs
	if z.legacyPausedOutputs || !d.started || d.server == nil || z.loop.blocked ||
		!z.ingressReady() || z.manager.AuthorizeFiles(z.comm, z.work) != nil {
		return nil
	}
	candidates := make(map[string][]string)
	for name, e := range d.entries {
		if e.state != "pending" && e.state != "retry" && e.state != "waiting" {
			continue
		}
		// Keep the original publication roster. A missing grant must not
		// turn a multi-recipient ambiguity into a single-recipient send.
		owners := z.outputOwners(e)
		if len(owners) == 0 || slices.ContainsFunc(owners, func(peer string) bool {
			return !slices.Contains(e.contacts, peer) || !z.wechat.UniquePeerSlot(peer) ||
				!z.permitted(&zoneTurn{work: z.work, peer: peer})
		}) {
			continue
		}
		candidates[name] = owners
	}
	return candidates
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
	var paused map[string][]string
	if z.wechat.Mode() == "manual" {
		paused = z.pausedOutputCandidates()
		if len(paused) == 0 {
			return
		}
		z.usedPausedOutputs = true
	}
	var items []orca.FileMeta
	code := ""
	if z.manager.AuthorizeFiles(z.comm, z.work) != nil {
		code = "not-configured"
	} else {
		var err error
		items, err = z.listOutputs(ctx)
		if err != nil {
			code = z.outputCode(err, "list")
		} else if paused != nil {
			items = slices.DeleteFunc(items, func(item orca.FileMeta) bool { return len(paused[item.Name]) == 0 })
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
		owners := paused[meta.Name]
		if paused == nil {
			owners = z.outputOwners(e)
		}
		// Preserve the stable candidate set, including throughout fetch retries.
		e.owners, e.fixed, e.legacyPending = owners, true, false
		if len(owners) == 0 {
			e.state = "unclaimed"
			_ = d.poller.Skip(meta)
			continue
		}
		if !z.directoryNoticeRoom(len(owners), meta.Size) {
			e.state = "waiting"
			continue
		}
		if len(owners) > 1 {
			_ = d.poller.Skip(meta)
			e.state = "ambiguous"
			for _, peer := range owners {
				text := "多位联系人同时使用工作区，未自动发送「" + meta.Name + "」。需要时请发 /取 " + meta.Name
				if !z.legacyOutput {
					text = "工作区 out/ 里新生成了文件「" + meta.Name + "」。那段时间不止一个人在用智能体，分不清是给谁的，没有自动发。是你要的话，发 /取 " + meta.Name
				}
				z.outputNote("", wxbridge.FileDecision{Peer: peer, Name: meta.Name, Status: "ambiguous"}, text, nil)
			}
			continue
		}
		peer := owners[0]
		var data []byte
		var err error
		if paused != nil {
			data, err = z.readPublishedOutput(ctx, peer, e)
		} else {
			data, err = z.fetchOutput(ctx, peer, e)
		}
		failure := ""
		if err != nil {
			failure = z.outputCode(err, "fetch")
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
			z.outputFailure("", peer, meta.Name, failure)
		}
	}
}

// Offers, policy holds, transfer errors and ambiguous ownership need
// notice slots only. Before revision 19 even those reserved the file size.
// Leave the poller's ledger untouched until all recipients can be notified.
func (z *zoneSession) directoryNoticeRoom(n int, size int64) bool {
	if !z.legacyOutputCapacity {
		size = 0
	}
	return z.outputSpace(n, size)
}

func (z *zoneSession) outputSpace(n int, size int64) bool {
	if n < 0 || n > 256-len(z.dispatch.notes) || size < 0 {
		return false
	}
	room := int64(outputStageLimit)
	if z.legacyOutputCapacity {
		room = 2 << 20
	}
	for _, note := range z.dispatch.notes {
		if note.attachment != nil {
			room -= int64(len(note.attachment.Data))
		}
	}
	return size <= room
}

func missingOutputText(name string) string {
	return "答复里提到了「" + name + "」，但工作区 data/transfer/out/ 里没有这个文件（只发直接放在 out/ 里的文件），没有发。让智能体把它放进 data/transfer/out/，或者发 /取 看那里有什么"
}

// Only a private directory lookup with an explicit missing-file decision
// produces this text. A similar answer or a generic output is insufficient.
func (n *dispatchNote) missingOutput() bool {
	d := n.file
	return n.kind == "output" && n.peer != "" && n.to == n.peer && n.member == "" && n.agent == "" &&
		n.attachment == nil && n.partial == nil && n.reply == nil && d != nil && d.Name != "" &&
		d.Status == "drop" && d.Reason == "not-found" && d.Peer == n.peer &&
		d.ID == "" && d.Media == "" && d.Size == 0 && len(d.Choices) == 0 &&
		(wxbridge.VisibleOutputName(d.Name) || wxbridge.NestedMissingLabel(d.Name)) && n.text == missingOutputText(d.Name)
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
	if decision.Reason == "not-found" && decision.Status != "failed" {
		status = "not-found"
	}
	if decision.Name != "" {
		z.recordFile(peer, decision.Name, status, false)
	}
}
func (z *zoneSession) outputFailure(id, peer, name, code string) {
	if !z.legacyOutput {
		d := wxbridge.FileDecision{Peer: peer, Name: name, Status: "failed", Reason: code}
		z.outputNote(id, d, wxbridge.OutputFailure(name, code, id == ""), nil)
		return
	}
	z.outputNote(id, wxbridge.FileDecision{Peer: peer, Name: name, Status: "failed"}, "暂时无法下载「"+name+"」，请稍后发 /取 "+name, nil)
}

func (z *zoneSession) sendOutput(id, peer string, e *outputEntry, data []byte, how string) {
	name := e.item.Name
	file := wxbridge.Attachment{Name: name, Data: data}
	var d wxbridge.FileDecision
	capacity := !z.legacyOutputCapacity && !z.outputSpace(1, int64(len(data)))
	if !z.legacyOutput {
		// CheckDirectory applies policy and confirmation before trying to
		// stage. A full queue must not consume a file ID or a got.json row.
		d = z.outbound.CheckDirectory(z.now, peer, how, file, z.outputs.fault == "stage" || capacity)
	} else if how == "auto" && !z.legacyReply {
		d = z.outbound.CheckPolled(z.now, peer, file)
	} else {
		d = z.outbound.Check(z.now, peer, how, file)
	}
	// A repeated mention may be suppressed or require confirmation.
	// Neither retires an outstanding claim or its directory binding.
	if e.state != "queued" || d.Status == "queued" || z.legacyOutputCapacity && d.Status != "failed" {
		e.state = d.Status
		if d.Status == "drop" {
			e.state = d.Reason
		}
	}
	switch d.Status {
	case "failed":
		text := wxbridge.OutputFailure(name, d.Reason, how == "auto")
		if capacity && z.outputs.fault != "stage" {
			text += "。稍后发 /取 " + name + " 再试"
		}
		z.outputNote(id, d, text, nil)
	case "queued":
		e.fileID = d.ID
		if f, ok := z.outbound.Take(z.now, peer, d.ID); ok {
			z.outputNote(id, d, "", &labFile{Name: f.Name, Data: f.Data})
		}
	case "offered":
		z.outputNote(id, d, offerText(d, z.legacyOutput), nil)
	case "held":
		z.archiveFileHold(peer, "", "", id, d)
		text := "文件未通过检查，已暂缓发送。"
		if !z.legacyOutput {
			text = wxbridge.OutputHeld(d)
		}
		z.outputNote(id, d, text, nil)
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

// The station and the synthetic workspace use separate transfer servers.
// Match their names as a single private out/ inventory without obtaining a
// second copy or treating a path in the answer as permission to claim it.
func (z *zoneSession) directoryMentions(t *zoneTurn, text string, names []string) ([]wxbridge.FileDecision, []string) {
	var handled []string
	if !z.legacyMentions {
		if t.output != nil {
			handled = append(handled, t.output.Name)
			for _, m := range t.members {
				handled = append(handled, m.item.Name)
			}
		}
		for _, a := range z.offers {
			if a.work == t.work && a.peer == t.peer && z.now.Sub(a.at) < 24*time.Hour {
				handled = append(handled, a.file.Name)
			}
		}
	}
	planner := wxbridge.PlanReplyMentions
	if z.legacyV26 {
		planner = wxbridge.PlanDirectoryMentions
	}
	plan, many := planner(t.peer, text, names, handled)
	if len(handled) > 0 && !z.usedReturnedNames {
		old, prior := planner(t.peer, text, names, nil)
		z.usedReturnedNames = !reflect.DeepEqual(plan, old) || !slices.Equal(many, prior)
	}
	return plan, many
}

// The direct act shortcut starts and ends a turn at the same simulated
// instant. Queuing, waiting for a connection and cancelled unsent turns
// must never make a contact the owner of a file.
func (z *zoneSession) finishActivity(t *zoneTurn, answered bool, source string) {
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
	if t.member != "" || !answered || z.outputs == nil && z.legacyV26 {
		return
	}
	reply, ok := z.queue.PendingReply(t.id)
	if !ok {
		return
	}
	// Source text is only a selector over this peer's verified inventory.
	// A saved URI is never opened or passed to a filesystem operation.
	if source == "" {
		source = reply.Text
	} else if restrictedContent([]byte(source)) {
		return
	}
	if !wxbridge.WantsFiles(source) {
		return
	}
	// A fresh directory is an empty inventory. Resolve explicit mentions
	// even before the first poll, without creating a server or granting access.
	var names []string
	var err error
	if z.outputs != nil {
		names, err = z.visibleOutputs(t.peer)
	} else if z.manager.AuthorizeFiles(z.comm, t.work) != nil || !z.authorized(t) {
		z.missingChannelNotice(t, source)
		return
	}
	if err != nil {
		if wxbridge.HasNamedOutput(source) {
			text := "未能读取工作区文件，请稍后发 /取 文件名。"
			d := wxbridge.FileDecision{Peer: t.peer, Status: "failed"}
			if !z.legacyOutput {
				d.Reason = z.outputCode(err, "list")
				text = wxbridge.MentionListFailure(d.Reason)
			}
			z.outputNote(t.id, d, text, nil)
		}
		return
	}
	plan, found := z.directoryMentions(t, source, names)
	for _, d := range plan {
		switch {
		case d.Status == "candidate":
			e := z.outputs.entries[d.Name]
			if !z.directoryNoticeRoom(1, e.item.Size) {
				continue
			}
			data, err := z.fetchOutput(context.Background(), t.peer, e)
			if err != nil {
				z.outputFailure(t.id, t.peer, d.Name, z.outputCode(err, "fetch"))
				continue
			}
			e.owners, e.fixed, e.legacyPending = z.outputOwners(e), true, false
			_ = z.outputs.poller.Remember(e.meta(), data)
			z.sendOutput(t.id, t.peer, e, data, "mention")
		case d.Reason == "many":
			text := "答复提到多份文件，请用 /取 文件名单独领取。\n" + strings.Join(d.Choices, "\n")
			if !z.legacyOutput {
				var files []wxbridge.OfferInfo
				for _, name := range found {
					e := z.outputs.entries[name]
					files = append(files, wxbridge.OfferInfo{Name: name, Size: int(e.item.Size), Modified: time.Unix(0, e.item.MTimeNS)})
				}
				text = fmt.Sprintf("答复里提到了 out/ 里的 %d 个文件，没有一个个发。要哪个发 /取 文件名：\n%s", len(found), wxbridge.RecentOutputLines(z.now, files))
			}
			z.outputNote(t.id, d, text, nil)
		case d.Reason == "not-found" && (wxbridge.VisibleOutputName(d.Name) || !z.legacyV26 && wxbridge.NestedMissingLabel(d.Name)):
			text := "在可领取的文件中没找到「" + d.Name + "」。"
			if !z.legacyOutput {
				text = missingOutputText(d.Name)
			}
			z.outputNote(t.id, d, text, nil)
		case d.Status == "held":
			z.outputNote(t.id, d, "文件名未通过检查。", nil)
		}
	}
}

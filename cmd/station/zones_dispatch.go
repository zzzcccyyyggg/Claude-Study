package main

import (
	"fmt"
	"slices"
	"time"
	"wscompute/orca"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Control messages and independent output receipts share this queue.
// Per-turn final replies and their attachments stay on the original queue. A shared order allows a caller to drain
// both streams without changing the older, final-replies-only peek operation.
type dispatchNote struct {
	// During old log replay a missing-mention warning was only a private
	// notice. Capture the original roster separately until the upgrade.
	oldMention                  *replyRoute
	groupHint                   *nativeGroupHint
	privateNotice               *privateNotice
	connectionText              *nativeConnectionText
	reply                       *replyRoute
	nativeID, nativeFolder      string
	partial                     *nativePartial
	stagedAt                    time.Time
	needsFiles                  bool
	cursor                      deliveryCursor
	marks                       wxbridge.TimingMarks
	file                        *wxbridge.FileDecision
	attachment                  *labFile
	serial                      uint64
	id, request, kind, text, to string
	peer, member, agent, thread string
	presented                   bool
	unaddressed                 bool
	unverifiedGroupSender       bool
	nativePlainText             bool
	waitingMinutes              int
	blockedPrompt               string
}

const unreachableText = "暂时连不上工作区里的智能体（Orca 通道不通，或者工作区没在运行）"

// Keep the terminal observation separate from its human-readable label.
// Only the fixed Dispatcher.BLOCKED reasons are portable.
func blockedPromptLabel(reason string) string {
	return map[string]string{
		"agent-approval-prompt":     "在问要不要批准执行命令或改文件",
		"agent-interactive-prompt":  "在等你在终端里选一个选项",
		"agent-trust-workspace":     "在问要不要信任这个目录",
		"agent-update-prompt":       "在问要不要更新版本",
		"agent-cwd-prompt":          "在问要不要换工作目录",
		"agent-hooks-review-prompt": "在等你审一下 hooks",
	}[reason]
}

func blockedPromptText(label, group string) string {
	stop := "/停"
	if group != "" {
		stop += " " + group
	}
	return "智能体停住了：" + label + "。要你在 Orca 里它的终端上处理，或者发 " + stop + " 打断；处理完以后答复会自动发回来"
}

type dispatchBackoff struct {
	since   time.Time
	problem string
	timer   orca.TargetBackoff
}

type dispatchState struct {
	stopped         map[string]dispatchBackoff
	sequence        uint64
	notes           []dispatchNote
	lastIn, lastOut time.Time
	lastReply       map[string]time.Time
}
type turnDispatch struct {
	failure        string
	cursor         deliveryCursor
	marks, carried wxbridge.TimingMarks
	early, keepAck bool
	started, sent  time.Time
	lastProblem    string
	completed      uint64
}

func (d *dispatchState) next() uint64 {
	d.sequence++
	return d.sequence
}

// Ordinary commands may fill free slots, but must never displace a
// confirmation or a task receipt. Give control traffic priority when
// reclaiming space. Older logs have no reply routes and retain their order.
func (z *zoneSession) reserveNotice(ordinary bool) bool {
	d := &z.dispatch
	if len(d.notes) < 256 {
		return true
	}
	if ordinary {
		return false
	}
	slot := -1
	for i := range d.notes {
		n := &d.notes[i]
		if n.presented || n.kind == "output" || n.partial != nil {
			continue
		}
		// Original answers have a target but no kind. An imported answer
		// is now a notice per segment, not a turn in the final-reply queue.
		// Losing one row would silently truncate the saved answer.
		if !z.legacyV35 && n.nativeID != "" && (n.kind == "answer" || n.kind == "notice" && n.agent != "") {
			continue
		}
		if n.reply != nil {
			slot = i
			break
		}
		if slot < 0 {
			slot = i
		}
	}
	if slot < 0 {
		return false
	}
	d.notes = slices.Delete(d.notes, slot, slot+1)
	return true
}

func queueFullText(agent, member string) string {
	if member != "" {
		return fmt.Sprintf("%s：排满了（已经有 %d 条在排队），这条没收，等前面的处理完再发", member, orca.QueueLimit)
	}
	return fmt.Sprintf("[%s] 排队的太多了（%d 条），这条没收，稍后再发", agent, orca.QueueLimit)
}

func (z *zoneSession) progress(t *zoneTurn, kind, text string, admin bool) bool {
	d := &z.dispatch
	to := t.peer
	if t.member == "" {
		text = "[" + t.agent + "] " + text
	} else if admin {
		to = z.wechat.PrimaryContact()
		if to == "" {
			return false
		}
		text = "[群「" + t.peer + "」的 " + t.agent + "] " + text
	} else {
		text = t.member + "：" + text
	}
	// A client consuming finals only must not accumulate unbounded notices.
	// Never evict a currently presented (but unconfirmed) receipt.
	if !z.reserveNotice(false) {
		return false
	}
	var marks wxbridge.TimingMarks
	if kind == "ack" {
		marks = t.dispatch.marks
	}
	seq := d.next()
	d.notes = append(d.notes, dispatchNote{marks: marks, serial: seq, id: fmt.Sprintf("notice-%s-%x", t.id, seq), request: t.id, kind: kind, unverifiedGroupSender: t.unverifiedGroupSender,
		text: text, to: to, peer: t.peer, member: t.member, agent: t.agent, thread: t.thread})
	if kind == "waiting" && t.member != "" && admin {
		d.notes[len(d.notes)-1].waitingMinutes = int(z.now.Sub(t.dispatch.sent) / time.Minute)
	}
	return true
}

func (z *zoneSession) admitted(t *zoneTurn, pos int) {
	if pos == 1 {
		if saved, ok := z.dispatch.stopped[t.thread]; ok {
			delete(z.dispatch.stopped, t.thread)
			if z.queue.ResumeBackoff(t.id, saved.timer) {
				t.dispatch.started, t.dispatch.lastProblem = saved.since, saved.problem
				if p, _ := z.queue.Progress(t.id); z.now.Before(p.Next) {
					return
				}
			}
		}
		t.dispatch.early = true
		t.dispatch.marks.Early = true
		if !z.progress(t, "ack", "已开始处理", false) && !z.legacyV35 {
			// Leave the real submission free to acknowledge after space
			// becomes available. Never persist an ack that wasn't queued.
			t.dispatch.early, t.dispatch.marks.Early = false, false
		}
	} else if t.member == "" {
		z.progress(t, "queued", fmt.Sprintf("排队中，前面还有 %d 条", pos-1), false)
	}
}

func (z *zoneSession) completed(t *zoneTurn, answered bool) {
	t.deferred = nil
	if t.scripts != nil {
		t.scripts, t.stationAnswer = nil, ""
	}
	if answered && t.output != nil && t.stationAnswer != "" {
		t.stationReceipt = t.stationAnswer
	}
	z.releaseAssistant(t)
	d := &z.dispatch
	t.dispatch.completed = d.next()
	t.legacyReply = z.legacyReply
	var mentionSource string
	if answered {
		original, withheld := t.terminal.ConsumeArchiveSource()
		z.archiveReply(t, original, withheld)
		if !z.legacyV37 && !withheld && !t.withheld {
			// Only the text shown in chat loses the generated-image block.
			// The dispatcher passes the original to the file hook once.
			mentionSource = original
		}
	}
	z.finishActivity(t, answered, mentionSource)
	// A final result supersedes any undelivered early acknowledgment to
	// this peer and target. Queue and retry notices retain their order.
	d.notes = slices.DeleteFunc(d.notes, func(n dispatchNote) bool {
		carry := !t.dispatch.keepAck && n.kind == "ack" && n.to == t.peer && n.agent == t.agent
		if carry {
			t.dispatch.carried = n.marks
		}
		return carry
	})
	if answered {
		if !z.legacyModel {
			z.hintModel(t)
		}
		if d.lastReply == nil {
			d.lastReply = make(map[string]time.Time)
		}
		d.lastReply[t.thread] = z.now
	}
}

func (z *zoneSession) dispatchFailure(t *zoneTurn, reason, question string, collecting bool) {
	text, admin := wxbridge.DispatchFailure(reason, question, collecting, t.member != "")
	t.dispatch.failure = text
	if admin != "" {
		z.progress(t, "warning", admin, true)
	}
}

func (z *zoneSession) backendProgress(t *zoneTurn, kind string, next orca.Transition, collecting bool, question string) {
	d := &t.dispatch
	// Explicit wait/probe/after frames collect an already accepted request,
	// even when the caller isn't using the bridge-tick collector.
	reading := collecting || kind == "wait" || kind == "probe" || kind == "after"
	switch next.Next {
	case "completed", "failed":
		if !z.legacyDispatch && next.Next == "failed" && !reading {
			// The original submit failure has no target in Outbox.put.
			// Only a collection failure supersedes the unsent ack.
			d.keepAck = true
		}
		z.completed(t, next.Next == "completed")
		// The explicit bridge collector already calls collectionExit for a
		// closed terminal. Do not enqueue a second administrator notice.
		if !z.legacyDispatch && next.Next == "failed" && !(collecting && next.Reason == "no-terminal") {
			z.usedDispatchDetail = true
			z.dispatchFailure(t, next.Reason, question, reading)
		}
		if (collecting || !z.legacyDispatch && reading) && next.Next == "completed" && d.lastProblem == "unreachable" {
			if !collecting {
				z.usedDispatchDetail = true
			}
			// The dispatcher enqueues the answer before the recovery notice.
			z.progress(t, "reconnected", "又连上工作区了", true)
			d.lastProblem = ""
		}
		return
	}
	if kind == "open" && d.started.IsZero() {
		d.started = z.now
	}
	if kind == "send" && next.Next == "wait" && (next.Signal == "delivered" || next.Signal == "started") {
		d.sent = z.now
		d.marks = d.marks.Submitted(z.now)
		z.activity.Start(t.peer, t.thread, z.now)
		if !z.legacyEvents && d.lastProblem == "unreachable" {
			z.progress(t, "reconnected", "又连上工作区了", true)
		}
		d.lastProblem = ""
		if !d.early {
			word := "已送达"
			if next.Signal == "started" {
				word = "已开始处理"
			}
			z.progress(t, "ack", word, false)
		}
		return
	}
	switch next.Signal {
	case "waiting":
		z.progress(t, "waiting", fmt.Sprintf("还在处理（已 %d 分钟）", int(z.now.Sub(d.sent)/time.Minute)), true)
	case "blocked":
		// The reason is an untrusted observation. Only print known labels.
		why := blockedPromptLabel(next.Reason)
		known := why != ""
		if why == "" {
			why = "在等人确认"
		}
		if !z.legacyDispatch || collecting && z.cli == nil {
			if !collecting || z.cli != nil {
				z.usedDispatchDetail = true
			}
			group := ""
			if t.member != "" {
				group = t.peer
			}
			if z.progress(t, "blocked", blockedPromptText(why, group), true) && known && group != "" {
				z.dispatch.notes[len(z.dispatch.notes)-1].blockedPrompt = next.Reason
			}
		} else {
			z.progress(t, "blocked", "智能体停住了："+why+"。请在 Orca 里核对，处理完后继续等待答复。", true)
		}
	default:
		if next.Delay <= 0 || next.Reason == "" || next.Reason == d.lastProblem {
			return
		}
		msg := map[string]string{
			"busy":        "智能体正忙，等它空下来再发",
			"blocked":     "智能体在终端里等确认，请在 Orca 里处理。",
			"starting":    "智能体还在启动，等它起来再发",
			"unreachable": "暂时连不上工作区里的智能体，连上以后自动继续，不用重发。",
		}[next.Reason]
		if !z.legacyEvents {
			switch next.Reason {
			case "unreachable":
				msg = unreachableText + "，这条留着，连上以后自动发，不用重发"
				if collecting || !z.legacyDispatch && reading {
					if !collecting {
						z.usedDispatchDetail = true
					}
					msg = unreachableText + "，智能体那边照样在做，连上以后自动把答复取回来，不用重发"
				}
			case "blocked":
				msg = "智能体在终端里等确认（权限或信任提示），要你在 Orca 里处理，处理完自动接着发"
			case "starting":
				msg = "智能体还在启动，等它起来再发"
			}
		}
		if msg != "" {
			d.lastProblem = next.Reason
			z.progress(t, "retry", msg, true)
		}
	}
}

// dispatchFront applies ordering and authorization to all delivery APIs.
func (z *zoneSession) dispatchFront() (int, *zoneTurn, error) {
	if z.connectionDown() {
		return z.connectionNotice()
	}
	d := &z.dispatch
	var note *dispatchNote
	// A paused file link must not starve later text acknowledgments.
	index := slices.IndexFunc(d.notes, func(n dispatchNote) bool {
		if n.reply != nil && n.reply.GroupNotice != "" && !z.replyAllowed(n.reply, n.to) {
			return false
		}
		// An early ack can outlive the request after /停.
		if !z.legacyV35 && n.unverifiedGroupSender {
			return false
		}
		if !z.legacyV42 && (n.groupHint != nil && !z.groupHintCurrent(n.groupHint) ||
			n.kind == "model-hint" && n.member != "" && n.groupHint == nil) {
			return false
		}
		return n.kind != "output" && !n.needsFiles || z.manager.AuthorizeFiles(z.comm, z.work) == nil
	})
	if index >= 0 {
		note = &d.notes[index]
	}
	if msg, ok := z.nextReply(); ok {
		t := z.turns[msg.RequestID]
		if t == nil {
			return -1, nil, errNoTurn
		}
		if note == nil || t.dispatch.completed < note.serial {
			return -1, t, nil
		}
	}
	if note == nil || !z.authorized(&zoneTurn{work: z.work, peer: note.peer, member: note.member}) {
		return -1, nil, errNoTurn
	}
	if note.reply != nil && !z.replyAllowed(note.reply, note.to) {
		return -1, nil, errNoTurn
	}
	if note.to != note.peer && (note.to != z.wechat.PrimaryContact() || !z.authorized(&zoneTurn{work: z.work, peer: note.to})) {
		return -1, nil, errNoTurn
	}
	return index, nil, nil
}

func (z *zoneSession) dispatchDelivery(q zoneInput) (row, error) {
	d := &z.dispatch
	if q.Op == "dispatch-peek" && (q.ID != "" || q.Message != nil || q.Task != "" || q.Answer != "" || q.Mode != "" || q.Roster != nil || q.Sequence != 0 || q.Zone != "" || len(q.Params) != 0 || q.Slot != 0 || q.Seconds != 0) {
		return nil, errNoTurn
	}
	index, turn, err := z.dispatchFront()
	if err != nil {
		return nil, err
	}
	if turn != nil {
		if q.Op != "dispatch-peek" {
			return nil, errNoTurn
		}
		return z.deliver(zoneInput{Op: "peek"})
	}
	note := &d.notes[index]
	parts := []string{}
	if note.text != "" {
		parts = append(parts, note.text)
	}
	if q.Op == "dispatch-peek" {
		note.presented = true
		out := row{"action": "notice", "kind": note.kind, "to": note.to, "id": note.id, "request": note.request, "parts": parts}
		if note.file != nil {
			out["file"] = *note.file
		}
		if note.attachment != nil {
			out["attachment"] = &labFile{Name: note.attachment.Name, Data: slices.Clone(note.attachment.Data)}
		}
		return out, nil
	}
	if !note.presented || note.id != q.ID || note.cursor.started {
		return nil, errNoTurn
	}
	if q.Op == "verify-delivery" {
		if res, err := z.confirmParts(q, note.to, parts, note.attachment != nil); res != nil || err != nil {
			return res, err
		}
	}
	if note.attachment != nil {
		z.recordFile(note.to, note.attachment.Name, "sent", false)
		z.confirmOutput(note.attachment.Name, note.file.ID)
	}
	z.measureText(note.marks)
	d.notes = slices.Delete(d.notes, index, index+1)
	d.lastOut = z.now
	return row{"action": "ack", "id": q.ID}, nil
}

// A change of primary recipient never transfers previously queued group
// notices to the new primary contact.
func (z *zoneSession) revokeProgress(old, next workspace.Record) {
	d := &z.dispatch
	withdrawn := func(n dispatchNote) bool {
		if !z.legacyV42 && n.groupHint != nil && !z.hintModelMatches(n.groupHint) {
			return true
		}
		if n.reply != nil && !n.reply.allowed(next, n.to) {
			return true
		}
		if n.to != n.peer && z.wechat.PrimaryContact() != n.to {
			return true
		}
		if n.member == "" {
			return !slices.ContainsFunc(next.Contacts, func(c workspace.Contact) bool { return c.Name == n.peer })
		}
		for _, g := range next.Groups {
			if g.Name == n.peer && g.Agent == n.agent && g.Self != n.member && slices.Contains(g.Members, n.member) {
				return !slices.ContainsFunc(old.Groups, func(o workspace.Group) bool {
					return o.Name == g.Name && o.Self == g.Self && (o.Agent == g.Agent || n.kind == "confirm-prompt")
				})
			}
		}
		return true
	}
	if x := z.loop.connection; x != nil {
		for name := range z.loop.told {
			if withdrawn(dispatchNote{peer: name, to: name}) {
				delete(z.loop.told, name)
			}
		}
		for name := range x.groups {
			if !slices.ContainsFunc(next.Groups, func(g workspace.Group) bool { return g.Name == name }) {
				delete(x.groups, name)
			}
		}
	}
	// The pending group OCR slot is bound to the group, not to an
	// assistant. Until confirmation, a change of target alone preserves
	// the prompt. A sent receipt still describes the original submission.
	for i := range d.notes {
		n := &d.notes[i]
		if grant := n.oldMention; grant != nil && grant.GroupNotice != "" && !grant.allowed(next, n.to) {
			// Preserve the historical outcome, but never revive a withdrawn
			// binding even if the old names are subsequently restored.
			n.oldMention = &replyRoute{}
		}
		if n.kind != "confirm-prompt" || n.member == "" {
			continue
		}
		for _, g := range next.Groups {
			if g.Name == n.peer && slices.ContainsFunc(old.Groups, func(o workspace.Group) bool {
				return o.Name == g.Name && o.Self == g.Self && o.Agent == n.agent
			}) {
				n.agent = g.Agent
				break
			}
		}
	}
	d.notes = slices.DeleteFunc(d.notes, withdrawn)
	for _, t := range z.turns {
		if h := t.groupHint; h != nil && !z.legacyV42 && withdrawn(dispatchNote{groupHint: h,
			to: h.To, peer: h.Peer, member: h.Member, agent: h.Agent}) {
			t.groupHint = nil
		}
	}
	z.archive.withdraw(withdrawn)
	z.delivery.unsent = slices.DeleteFunc(z.delivery.unsent, func(f failedText) bool {
		return withdrawn(dispatchNote{peer: f.peer, agent: f.agent, member: f.member, to: f.to})
	})
	active := map[string]bool{}
	for _, peer := range next.Contacts {
		for _, t := range z.wechat.DispatchTargets(peer.Name) {
			active[t.Thread] = true
		}
	}
	for _, g := range next.Groups {
		for _, t := range z.wechat.DispatchTargets(g.Name) {
			active[t.Thread] = true
		}
	}
	for thread := range d.stopped {
		if !active[thread] {
			delete(d.stopped, thread)
		}
	}
	for thread := range d.lastReply {
		if !active[thread] {
			delete(d.lastReply, thread)
		}
	}
}

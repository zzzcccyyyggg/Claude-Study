package main

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"wscompute/orca"
	"wscompute/wxbridge"
)

// Each segment advances independently. Only failed attempts may be retried.
type deliveryCursor struct {
	index, failures int
	started         bool
	unconfirmed     bool
}
type failedText struct {
	at                            time.Time
	needsFiles                    bool
	id                            string
	index                         int
	to, peer, member, agent, text string
}
type bridgeDelivery struct {
	pacer    wxbridge.DrainPacer
	timing   *wxbridge.Timing
	problems []string
	unsent   []failedText
}

func (z *zoneSession) measureText(m wxbridge.TimingMarks) {
	if !z.legacyDelivery {
		if measured := m.Measure(z.now); measured != nil {
			z.delivery.timing = measured
		}
	}
}
func (z *zoneSession) noteProblem(code string) {
	if code == "" {
		return
	}
	d := &z.delivery
	if len(d.problems) >= 3 {
		d.problems = slices.Delete(d.problems, 0, 1)
	}
	d.problems = append(d.problems, code)
}
func (z *zoneSession) deliveryDelay() int64 {
	delta := z.delivery.pacer.Next(z.now).Sub(z.now)
	return (delta + time.Millisecond - 1).Milliseconds()
}

// Resolve a previously presented part without opening a new delivery.
type drainPart struct {
	groupHint                                         *nativeGroupHint
	reply                                             *replyRoute
	needsFiles                                        bool
	cursor                                            *deliveryCursor
	marks                                             wxbridge.TimingMarks
	peer, member, agent, to, kind, text, name, fileID string
	count                                             int
	source                                            string
	position                                          int
	turn                                              *zoneTurn
}

func (z *zoneSession) pendingPart(id string) (drainPart, error) {
	var part drainPart
	if strings.HasPrefix(id, "claim-") {
		for i := range z.claims {
			c := &z.claims[i]
			if c.id != id || z.now.Sub(c.at) >= 24*time.Hour {
				continue
			}
			if !z.authorized(&zoneTurn{peer: c.peer, work: z.work}) || z.manager.AuthorizeFiles(z.comm, z.work) != nil {
				break
			}
			return drainPart{cursor: &c.cursor, peer: c.peer, to: c.peer, name: c.name, kind: "file", fileID: c.fileID, source: "claim", position: i, count: 1}, nil
		}
		return part, errNoTurn
	}
	pos, t, err := z.dispatchFront()
	if err != nil {
		return part, err
	}
	if t == nil {
		n := &z.dispatch.notes[pos]
		if !n.presented || n.id != id {
			return part, errNoTurn
		}
		part = drainPart{groupHint: n.groupHint, reply: n.reply, needsFiles: n.needsFiles, cursor: &n.cursor, marks: n.marks, peer: n.peer, member: n.member, agent: n.agent, to: n.to, kind: "notice", text: n.text, source: "notice", position: pos, count: 1}
		if n.kind == "ack" {
			part.kind = "ack"
		} else if n.reply != nil && n.reply.GroupNotice != "" && n.kind != "mention-off-screen" {
			// Both _recover_inflight and _send_failed set kind="notice".
			// Their ownership metadata does not turn them into replies.
			part.kind = "notice"
		} else if !z.legacyV41 && n.missingOutput() {
			// OutFiles._mention sends an ordinary text. Its failure archive
			// and follow-up still require the original file authorization.
			part.kind, part.needsFiles = "text", true
		} else if !z.legacyRecoveryFailure && n.recoveryText() {
			// Dispatcher._tell and Bridge.say omit kind for these rows.
			part.kind = "text"
		} else if !z.legacyV37 && z.plainDispatchText(n) {
			part.kind = "text"
		} else if !z.legacyV36 && n.nativeID != "" && (n.nativePlainText || n.kind == "answer") {
			// Dispatcher.answer omits kind. The preview may label the row
			// as a notice, but only an explicit notice suppresses archiving.
			part.kind = "text"
		} else if !z.legacyV24 && (n.reply != nil || isConfirmation(n.kind) || n.kind == "queue-full") {
			// These are plain messages in sendq. A failed text must be
			// archived once. A warning about that failure stays a notice.
			part.kind = "text"
		}
		if n.attachment != nil {
			part.kind, part.name, part.fileID = "file", n.attachment.Name, n.file.ID
		}
		return part, nil
	}

	msg, ok := z.nextReply()
	if !ok || msg.ID != id || !t.presented || !z.authorized(t) || t.agent != msg.Agent || t.work != msg.Workspace || t.thread != msg.Sender {
		return part, errNoTurn
	}
	if (t.decision != nil || t.output != nil) && z.manager.AuthorizeFiles(z.comm, t.work) != nil {
		return part, errNoTurn
	}
	parts, _ := z.splitReply(msg.Text, t)
	if t.decision != nil && t.decision.Status == "offered" {
		parts = append(parts, t.offerText())
	}
	index := t.dispatch.cursor.index
	part = drainPart{needsFiles: t.output != nil || t.decision != nil, cursor: &t.dispatch.cursor, peer: t.peer, member: t.member, agent: t.agent, to: t.peer, kind: "text", turn: t, source: "final", count: len(parts)}
	if index == 0 {
		part.marks = t.dispatch.carried
	}
	if t.output != nil {
		part.count++
	}
	if index < 0 || index >= part.count {
		return drainPart{}, errNoTurn
	}
	if index < len(parts) {
		part.text = parts[index]
	} else {
		part.kind, part.name = "file", t.output.Name
	}
	return part, nil
}

func (n *dispatchNote) recoveryText() bool {
	return n.kind == "blocked" && n.blockedPrompt != "" && n.member != "" && n.to != n.peer ||
		n.connectionText != nil && n.kind == n.connectionText.Kind && n.member == "" && n.to == n.peer
}

// These dispatcher messages use Outbox.put without an explicit kind.
// Group waiting and model guidance go to the primary contact and remain
// subject to both authorizations. Other progress and notices are unchanged.
func (z *zoneSession) plainDispatchText(n *dispatchNote) bool {
	if n.agent == "" || n.attachment != nil || n.needsFiles || n.file != nil || n.reply != nil || n.partial != nil {
		return false
	}
	if n.member != "" {
		return (n.kind == "waiting" || !z.legacyV42 && n.kind == "model-hint" && n.groupHint != nil) &&
			n.to != n.peer && n.to == z.wechat.PrimaryContact()
	}
	return n.to == n.peer && (n.kind == "queued" || n.kind == "waiting" || n.kind == "model-hint")
}

func (z *zoneSession) deliveryEvent(q zoneInput) (row, error) {
	if q.Answer != "" || q.Task != "" || q.Message != nil || q.Seconds != 0 || q.Zone != "" || q.Sequence != 0 || q.Roster != nil || q.Slot != 0 || len(q.Params) > 0 || q.Index < 0 || !z.ingressReady() {
		return nil, errNoTurn
	}
	switch q.Op {
	case "delivery-status":
		if q.ID != "" || q.Mode != "" {
			return nil, errNoTurn
		}
		return row{"action": "delivery-status", "delay_ms": z.deliveryDelay(), "timing": z.delivery.timing, "problems": slices.Clone(z.delivery.problems), "unsent": z.unsentCount()}, nil
	case "unsent":
		if q.Mode != "" {
			return nil, errNoTurn
		}
		for _, x := range z.delivery.unsent {
			if x.id == q.ID && x.index == q.Index && (!x.needsFiles || z.manager.AuthorizeFiles(z.comm, z.work) == nil) && z.authorized(&zoneTurn{work: z.work, peer: x.peer, member: x.member}) &&
				(x.to == x.peer || x.to == z.wechat.PrimaryContact()) {
				return row{"action": "unsent", "id": x.id, "index": x.index, "text": x.text, "to": x.to}, nil
			}
		}
		return z.archivedUnsent(q)
	}
	p, err := z.pendingPart(q.ID)
	if err != nil || q.Index != p.cursor.index {
		return nil, errNoTurn
	}
	observed, err := z.drainObservation(p, q)
	if err != nil {
		return nil, err
	}
	out := row{"action": "drained", "id": q.ID, "index": q.Index, "done": false, "status": observed, "delay_ms": z.deliveryDelay()}
	if observed == "pending" {
		return out, nil
	}
	result, err := z.delivery.pacer.Step(z.now, p.kind, observed, p.cursor.failures)
	if err != nil {
		return nil, errNoTurn
	}
	out["status"], out["delay_ms"], out["reason"] = result.Status, z.deliveryDelay(), result.Reason
	if result.Status == "wait" {
		return out, nil
	}
	p.cursor.started, p.cursor.failures = true, result.Failures
	if result.Done {
		// A cold export can only discard parts known to have been sent.
		// Keep all other outcomes tied to their original delivery history.
		if result.Status != "sent" {
			p.cursor.unconfirmed = true
		}
		p.cursor.index++
		out["done"] = p.cursor.index == p.count
		z.finishPart(p, q, result)
	}
	return out, nil
}

func (z *zoneSession) drainObservation(p drainPart, q zoneInput) (string, error) {
	if q.Mode != "" {
		if len(q.Delivery) != 0 || q.Mode != "error" && (p.kind != "file" || q.Mode != "missing") {
			return "", errNoTurn
		}
		return q.Mode, nil
	}
	if len(q.Delivery) != 1 {
		return "", errNoTurn
	}
	v, err := z.wechat.CheckDelivery(p.to, p.text, p.kind == "file", q.Delivery[0])
	if err != nil {
		return "", errNoTurn
	}
	switch v.Reason {
	case "wrong-chat":
		return "switch", nil
	case "not-sent", "not-pasted":
		return v.Reason, nil
	}
	return v.Status, nil
}

func (z *zoneSession) finishPart(p drainPart, q zoneInput, result wxbridge.DrainResult) {
	z.noteProblem(result.Note)
	if result.Status == "sent" {
		z.dispatch.lastOut = z.now
		if p.kind != "file" {
			z.measureText(p.marks)
		}
	}
	if p.kind == "file" {
		z.recordFile(p.peer, p.name, result.Status, false)
		if z.outputs != nil && p.fileID != "" {
			if e := z.outputs.entries[p.name]; e != nil && e.fileID == p.fileID {
				e.state = result.Status
			}
		}
	}
	var saved string
	if result.KeepText {
		if p.source == "notice" && z.dispatch.notes[p.position].recoveryText() {
			z.usedRecoveryFailure = true
		}
		saved = z.saveFailedPart(p, q)
	}
	noSource := false
	if p.cursor.index == p.count {
		switch p.source {
		case "claim":
			c := z.claims[p.position]
			z.claims = slices.Delete(z.claims, p.position, p.position+1)
			if !z.legacyV24 && (result.Status == "failed" || result.Status == "unsure") {
				if c.retry != nil {
					noSource = !z.restoreClaimSource(c)
				} else {
					// An old, expired or replaced claim cannot recover a file by name.
					noSource = z.outputs == nil || z.outputs.entries[c.name] == nil ||
						z.outputs.entries[c.name].fileID != c.fileID
				}
			}
		case "notice":
			if link := z.dispatch.notes[p.position].partial; link != nil && p.cursor.unconfirmed {
				link.uncertain = true
			}
			z.dispatch.notes = slices.Delete(z.dispatch.notes, p.position, p.position+1)
		case "final":
			// The same event validated the exact queue head in pendingPart.
			if z.ackReply(q.ID) {
				z.discardTurn(p.turn.id)
			}
		}
	}
	if result.Notice {
		text := result.NoticeText(p.name)
		if noSource {
			text = "文件没能确认发出去，原领取项已不可用。请检查会话，必要时重新生成文件。"
		}
		if result.KeepText && !z.legacyArchive {
			text = archiveNotice(text, saved)
		}
		to := p.to
		if p.member != "" && p.to == p.peer {
			to = z.wechat.PrimaryContact()
			if p.source == "notice" && p.kind == "text" {
				text = "[群「" + p.peer + "」] " + text
			} else {
				text = "群「" + p.peer + "」" + text
			}
		}
		if issue := z.bridgeNotice("delivery-issue", text, to, p.peer, p.member, p.agent, p.needsFiles || p.kind == "file"); issue != nil {
			issue.groupHint = p.groupHint
			if p.kind == "file" && !noSource && p.member == "" && p.peer == to {
				issue.privateNotice = &privateNotice{Reason: result.Reason, Name: p.name}
			}
			if p.reply != nil && p.reply.GroupNotice != "" {
				// The secondary notice references a private failed delivery.
				// Retain its owner until it is dismissed or withdrawn.
				issue.reply = p.reply
			}
		}
	}
}

func (z *zoneSession) bridgeNotice(kind, text, to, peer, member, agent string, needsFiles bool) *dispatchNote {
	d := &z.dispatch
	if to == "" || text == "" {
		return nil
	}
	if !z.reserveNotice(kind == "reply") {
		return nil
	}
	seq := d.next()
	id := fmt.Sprintf("notice-bridge-%x-%x", z.allocation, seq)
	// Import compacts the queue. Scope runtime acknowledgments to the
	// imported source so a stale receipt cannot consume a new queue head.
	// Native IDs are kept separately for the next export.
	if !z.legacyV24 && z.collectSource != "" {
		id += "-" + z.collectSource[:32]
	}
	d.notes = append(d.notes, dispatchNote{needsFiles: needsFiles, serial: seq, id: id, kind: kind, text: text, to: to, peer: peer, member: member, agent: agent})
	return &d.notes[len(d.notes)-1]
}

// Skip suspended files and unverified group replies without blocking
// other chats. Older transcripts retain their original delivery order.
func (z *zoneSession) suspendedReplies() map[string]bool {
	filesPaused := !z.legacyDelivery && z.manager.AuthorizeFiles(z.comm, z.work) != nil
	var suspended map[string]bool
	for id, t := range z.turns {
		if z.unverifiedGroup(t) || filesPaused && (t.output != nil || t.decision != nil) {
			if suspended == nil {
				suspended = map[string]bool{}
			}
			suspended[id] = true
		}
	}
	return suspended
}
func (z *zoneSession) nextReply() (orca.Reply, bool) {
	return z.queue.PeekExcept(z.suspendedReplies())
}
func (z *zoneSession) ackReply(id string) bool {
	return z.queue.AckExcept(id, z.suspendedReplies())
}

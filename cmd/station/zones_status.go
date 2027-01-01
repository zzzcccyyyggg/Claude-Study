package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"wscompute/orca"
	"wscompute/wxbridge"
)

// interruptOrca sends the original bridge's fixed ESC control byte to the
// currently owned terminal. It never accepts arbitrary key data and it does
// not change queue progress. A successful call only proves that Orca accepted
// the key event, so the submitted request remains in-flight until a later
// screen observation reports its final state.
func (z *zoneSession) interruptOrca(r wxbridge.Result) bool {
	if z == nil || z.cli == nil || z.cli.interrupt == nil || !z.cliBound() ||
		!z.authorized(&zoneTurn{work: z.work, peer: r.Peer, member: r.Sender}) {
		return false
	}
	session := ""
	for _, p := range z.queue.Pending() {
		if p.Workspace == z.work && p.Sender == r.Thread && p.Agent == r.Agent &&
			z.terminalOwners[p.Session] == r.Peer {
			session = p.Session
			break
		}
	}
	if session == "" {
		return false
	}
	handle := z.backend.OwnedHandle(session)
	if handle == "" {
		return false
	}
	p := orca.Receipt{Session: session, Workspace: z.work, Sender: r.Thread, Agent: r.Agent}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ok, err := z.cli.interrupt(ctx, p, handle)
	return err == nil && ok
}

// Timings use the shared synthetic clock. Neither status nor listing
// includes terminal text, file names, retry handles or request bodies.
type dispatchStatus struct {
	phase   string
	since   time.Time
	pending int
}

func (z *zoneSession) targetStatus(thread string) dispatchStatus {
	s := dispatchStatus{phase: "空闲"}
	for _, r := range z.queue.Pending() {
		if r.Sender != thread || r.Workspace != z.work {
			continue
		}
		s.pending++
		t := z.turns[r.ID]
		if t == nil || s.pending > 1 {
			continue
		}
		p, _ := z.queue.Progress(r.ID)
		switch p.Phase {
		case "sent":
			s.phase, s.since = "等答复", t.dispatch.sent
		case "queued":
			if p.Reason != "" && !t.dispatch.started.IsZero() {
				s.phase, s.since = "发送中", t.dispatch.started
			}
		case "sending":
			s.phase, s.since = "发送中", t.dispatch.started
		}
	}
	if stopped, ok := z.dispatch.stopped[thread]; ok && s.pending == 0 {
		s.phase, s.since = "发送中", stopped.since
	}
	return s
}

func (z *zoneSession) ago(at time.Time) string {
	if at.IsZero() {
		return "还没有"
	}
	return fmt.Sprintf("%d 分钟前", int(z.now.Sub(at)/time.Minute))
}

func (z *zoneSession) describe(r wxbridge.Result, mode string) string {
	var lines []string
	var queues []wxbridge.QueueCount
	for _, t := range z.wechat.DispatchTargets(r.Peer) {
		status := z.targetStatus(t.Thread)
		if r.Command == "bridge" {
			queues = append(queues, wxbridge.QueueCount{Target: t.Agent, Count: status.pending})
			lines = append(lines, fmt.Sprintf("%s %d", t.Agent, status.pending))
			continue
		}
		state := terminalLabel("unknown")
		if z.legacyWorkflow {
			// Preserve the installation/queue heuristic in pre-v5 receipts.
			if view, err := z.manager.SetupStatus(z.work); err == nil {
				for _, a := range view.Agents {
					if a.ID == t.Agent && a.State != "ok" {
						state = "未运行"
					}
				}
			}
			if status.phase != "空闲" {
				state = "忙"
			} else if !z.dispatch.lastReply[t.Thread].IsZero() && state != "未运行" {
				state = "空闲"
			}
		} else if mode != "probe-failed" {
			state = terminalLabel(z.terminal(r.Peer, t.Thread, t.Agent).State)
		}
		mark := " "
		if t.Agent == r.Agent {
			mark = "*"
		}
		lines = append(lines, fmt.Sprintf("%s %s：%s，队列 %d 条", mark, t.Agent, state, status.pending))
	}
	if r.Command == "list" {
		return strings.Join(lines, "\n")
	}
	count := z.summarySendCount()
	if !z.legacyDelivery {
		brief := wxbridge.BridgeSummary{State: "running", Current: r.Agent, Queues: queues, Pending: count, LastIn: z.dispatch.lastIn, LastOut: z.dispatch.lastOut, Notes: z.delivery.problems, Timing: z.delivery.timing}
		if !z.legacyArchive && slices.ContainsFunc(z.archive.records, func(entry archiveRecord) bool {
			return entry.peer == r.Peer && entry.member == r.Sender && entry.item.Folder == "unsent" && z.archiveAllowed(entry)
		}) {
			return brief.Text(z.now)
		}
		return strings.ReplaceAll(brief.Text(z.now), "（全文在通讯区 unsent/）", "")
	}
	return fmt.Sprintf("微信桥：运行中；当前目标 %s；排队 %s；待发回 %d 条；上次收到 %s，上次发出 %s", r.Agent, strings.Join(lines, "、"), count, z.ago(z.dispatch.lastIn), z.ago(z.dispatch.lastOut))
}

func (z *zoneSession) summarySendCount() int {
	if !z.legacyV19 {
		return z.sendCount()
	}
	// Older /桥 replies counted finished turns, excluding claim receipts.
	// Keep the original text when checking the recorded response hash.
	count := len(z.dispatch.notes)
	for id := range z.turns {
		if _, ok := z.queue.Progress(id); !ok {
			count++
		}
	}
	return count
}

func (z *zoneSession) dispatchCommand(r wxbridge.Result, out row) row {
	return z.dispatchObserved(r, out, "")
}

func (z *zoneSession) dispatchObserved(r wxbridge.Result, out row, mode string) row {
	if !z.ingressReady() || r.ReplyTo == "" || r.Peer != r.ReplyTo && !z.mayQueryGroup(r) {
		return row{"action": "drop", "reason": "unavailable"}
	}
	out["action"], out["command"], out["to"] = "reply", r.Command, r.ReplyTo
	if r.Command == "list" || r.Command == "bridge" {
		out["text"] = z.describe(r, mode)
		return out
	}
	status := z.targetStatus(r.Thread)
	out["pending"] = status.pending
	prefix := ""
	if r.Peer != r.ReplyTo {
		prefix = "群「" + r.Peer + "」："
	}
	if r.Command == "status" {
		phase := status.phase
		if !status.since.IsZero() {
			phase += fmt.Sprintf("（%d 分钟）", int(z.now.Sub(status.since)/time.Minute))
		}
		out["text"] = fmt.Sprintf("%s[%s] %s；队列 %d 条；上次答复：%s", prefix, r.Agent, phase, status.pending, z.ago(z.dispatch.lastReply[r.Thread]))
		return out
	}
	// Stop can retire queued work only. A submitted or uncertain request
	// may still return a result and must retain its original receipt.
	pending := z.queue.Pending()
	// The previous dispatcher kept the timer on the request. Capturing it
	// before removal matches the reference per-target worker, including
	// its phase and notification suppression across an empty queue.
	if !z.legacyEvents {
		for _, p := range pending {
			if p.Workspace != z.work || p.Sender != r.Thread || p.Agent != r.Agent {
				continue
			}
			if timer, ok := z.queue.PendingBackoff(p.ID); ok {
				if t := z.turns[p.ID]; t != nil {
					if z.dispatch.stopped == nil {
						z.dispatch.stopped = make(map[string]dispatchBackoff)
					}
					z.dispatch.stopped[r.Thread] = dispatchBackoff{t.dispatch.started, t.dispatch.lastProblem, timer}
				}
			}
			break
		}
	}
	count := z.queue.Stop(z.work, r.Thread, r.Agent)
	for _, p := range pending {
		if p.Workspace != z.work || p.Sender != r.Thread || p.Agent != r.Agent {
			continue
		}
		if _, ok := z.queue.Progress(p.ID); ok {
			continue
		}
		z.finishActivity(z.turns[p.ID], false, "")
		z.discardTurn(p.ID)
		// An already queued notice is independent of task cancellation.
		// Explicit contact revocation still clears both.
		if z.legacyEvents {
			z.dispatch.notes = slices.DeleteFunc(z.dispatch.notes, func(n dispatchNote) bool { return n.request == p.ID })
		}
	}
	z.wechat.SetBusy(r.Thread, z.hasReady(r.Thread))
	out["discarded"] = count
	out["retained"] = status.pending - count
	if z.legacyEvents {
		out["text"] = fmt.Sprintf("%s[%s] 已清掉排队的 %d 条，保留进行中的 %d 条。", prefix, r.Agent, count, status.pending-count)
	} else if z.cli != nil {
		if z.interruptOrca(r) {
			out["text"] = fmt.Sprintf("%s[%s] 已发中断，清掉了排队的 %d 条", prefix, r.Agent, count)
		} else {
			out["text"] = fmt.Sprintf("%s[%s] 中断没发出去（%s），清掉了排队的 %d 条", prefix, r.Agent, unreachableText, count)
		}
	} else if !z.legacyWorkflow && mode != "interrupt-failed" && z.terminal(r.Peer, r.Thread, r.Agent).Live {
		out["text"] = fmt.Sprintf("%s[%s] 已发中断，清掉了排队的 %d 条", prefix, r.Agent, count)
	} else {
		out["text"] = fmt.Sprintf("%s[%s] 中断没发出去（%s），清掉了排队的 %d 条", prefix, r.Agent, unreachableText, count)
	}
	return out
}

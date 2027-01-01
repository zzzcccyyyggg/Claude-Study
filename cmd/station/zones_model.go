package main

import (
	"strings"
	"wscompute/wxbridge"
)

// Replacing a terminal changes neither the routing key nor the delivery
// destination of any final answer still waiting in the outbox.
func (z *zoneSession) changeModel(r wxbridge.Result, closed bool) wxbridge.Result {
	session, err := z.queue.EnsureSession(z.work, r.Thread, r.Agent)
	if err != nil {
		r.ModelChanged = false
		r.Reply = "工作区暂时不可用，请稍后再试。"
		return r
	}
	z.modelsChanged = true
	// Dispatcher.relaunch replaces the terminal but keeps the target's
	// lastReply clock. Preserve the old reset only while replaying it.
	if z.legacyV42 {
		delete(z.dispatch.lastReply, r.Thread)
	}
	if z.cli != nil {
		closed = z.closeOrca(session, r)
	}
	z.fixture.Relaunch(session, closed)
	if z.backend.Relaunch(session, closed) == "close-failed" {
		if z.cli != nil {
			r.ModelChanged = false
			cmd := (wxbridge.ModelChoice{Agent: z.chatEngine(r.Agent, r.Thread), Model: r.Model, Effort: r.Effort}).Command()
			r.Reply = "新命令已经记下（" + cmd + "），旧会话可能没关掉。请在 Orca 里手动核对。下一条消息会新开终端。"
			return r
		}
		return r.ModelCloseFailed()
	}
	if z.cli != nil && !closed {
		r.Reply = strings.Replace(r.Reply, "这个会话已关掉，", "", 1)
	}
	r.ModelChanged = false
	return r
}

func (r *zoneRoute) resetModels() {
	r.wechat.ResetModels()
	r.modelsChanged = false
}

func (z *zoneSession) hintModel(t *zoneTurn) {
	msg, ok := z.queue.PendingReply(t.id)
	if !ok || msg.Kind != "answer" || msg.Session != t.session || msg.Sender != t.thread {
		return
	}
	hint := t.choice.Hint(t.agent, msg.Text)
	if hint == "" {
		return
	}
	if t.member != "" && !z.legacyV42 && (t.groupHint == nil || !z.groupHintCurrent(t.groupHint)) {
		return
	}
	if z.progress(t, "model-hint", strings.TrimPrefix(hint, "["+t.agent+"] "), true) && t.member != "" {
		z.dispatch.notes[len(z.dispatch.notes)-1].groupHint = t.groupHint
	}
}

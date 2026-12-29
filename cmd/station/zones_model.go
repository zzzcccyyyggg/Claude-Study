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
	delete(z.dispatch.lastReply, r.Thread)
	z.fixture.Relaunch(session, closed)
	if z.backend.Relaunch(session, closed) == "close-failed" {
		return r.ModelCloseFailed()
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
	z.progress(t, "model-hint", strings.TrimPrefix(hint, "["+t.agent+"] "), true)
}

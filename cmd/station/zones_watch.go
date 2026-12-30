package main

import (
	"encoding/json"
	"reflect"
	"time"

	"wscompute/wxbridge"
)

// Keep a real observation separate from the manual bridge-status-file
// projection. Reading the desktop or the operator panel must never move
// the last heartbeat forward. Only the event loop publishes a new one.
type bridgeMonitor struct {
	watch            *wxbridge.Watch
	current, pending json.RawMessage
	due              time.Time
}

func (m *bridgeMonitor) read(now time.Time) json.RawMessage {
	if m.pending != nil && !now.Before(m.due) {
		return m.pending
	}
	return m.current
}

func (m *bridgeMonitor) publish(s row, now time.Time, delay time.Duration) {
	m.current = m.read(now)
	m.pending = nil
	m.due = now.Add(delay)
	s["updatedAt"] = m.due.Unix()
	data, _ := json.Marshal(s)
	if delay > 0 {
		m.pending = data
	} else {
		m.current = data
	}
}

func (z *zoneSession) watchOff() bool {
	c, ok := z.manager.Get(z.comm)
	return !ok || c.State != "running" || !z.manager.BridgeEnabled(z.comm) || z.orcaRuntime.Down(z.comm)
}

func (z *zoneSession) watchEvent(q zoneInput) (row, error) {
	if !reflect.DeepEqual(q, zoneInput{Op: q.Op, Mode: q.Mode}) || z.legacyDelivery || z.zoneRoute == nil || z.wechat == nil {
		return nil, errNoTurn
	}
	m := &z.loop.monitor
	if q.Op == "bridge-describe" && q.Mode == "" {
		sample := wxbridge.StatusSample{Status: m.read(z.now), Off: z.watchOff()}
		report := sample.Describe(z.now)
		out := row{"action": "bridge-describe", "fresh": report.Fresh, "text": report.Text, "exit_code": report.Code,
			"status": sample.Status}
		if m.watch != nil {
			out["watch"] = m.watch.Status(z.now)
			since := m.watch.Since()
			stamp := since.Unix()
			out["started"] = m.watch.Running() && !since.IsZero() && wxbridge.FreshStatus(sample.Status, z.now, &stamp)
		}
		return out, nil
	}
	if q.Op == "bridge-watch" && q.Mode == "interrupt" {
		if m.watch == nil || !m.watch.Running() {
			return nil, errNoTurn
		}
		var items = []row{}
		if !z.connectionIdle() {
			r := cycleRound{z: z, items: items}
			r.flush(true, false)
			items = r.items
			state := z.loop.cycle.State()
			z.loop.status = z.loopStatus(state, z.now)
			doc := z.bridgeStatusFile()
			doc["state"] = state
			m.publish(doc, z.now, 0)
		}
		z.loop.restart = true
		return row{"action": "bridge-watch", "result": "interrupted", "exit_code": 0, "items": items, "watch": m.watch.Exit(z.now, 0, z.watchOff())}, nil
	}
	if q.Op != "bridge-watch" || (q.Mode != "" && q.Mode != "start" && q.Mode != "once") {
		return nil, errNoTurn
	}
	// The direct start command checks off before launching the supervisor.
	// A desktop autostart may instead wait for the component to be enabled.
	if q.Mode == "start" && z.watchOff() {
		return row{"action": "bridge-watch", "result": "off", "exit_code": 3, "stderr": "微信桥已被管理员关闭（在管理页面的服务状态里可以重新打开）\n"}, nil
	}
	if m.watch == nil {
		m.watch = new(wxbridge.Watch)
	}
	state := "started"
	if !m.watch.Start(q.Mode == "once") {
		state = "already-running"
	}
	out := row{"action": "bridge-watch", "result": state, "exit_code": 0, "watch": m.watch.Status(z.now)}
	if q.Mode == "start" {
		out["stdout"] = wxbridge.StartMessage()
	}
	return out, nil
}

// A sleeping worker never consumes a connection sample, chat capture,
// submission, or delivery receipt. Time and other allocations still advance.
func (z *zoneSession) pollWatch() row {
	m := &z.loop.monitor
	if m.watch == nil {
		return nil
	}
	step := m.watch.Poll(z.now, z.watchOff(), z.yield.Blocked())
	if step.Launch {
		z.loop.restart = true
	}
	if step.Run {
		return nil
	}
	state := z.loop.cycle.State()
	if state == "" {
		state = "starting"
	}
	if step.Phase == "disabled" || step.Phase == "off" {
		state = "off"
	}
	if step.Phase == "yield" {
		state = "diag"
	}
	if z.connectionIdle() && step.Phase == "idle" {
		state = "not-ready"
	}
	return row{"action": "bridge-tick", "result": "waiting", "watch": step, "wait_ms": step.WaitMS,
		"selection": "idle", "to": "", "items": []row{}, "state": state, "read": false, "exit_code": step.Code, "observed": false}
}

func (z *zoneSession) finishWatch(out row, b wxbridge.CycleStep) {
	m := &z.loop.monitor
	if b.WriteStatus {
		doc := z.bridgeStatusFile()
		doc["state"] = b.State
		delay := time.Duration(0)
		if b.Result == "error" && m.watch != nil {
			// The original exception handler sleeps before its forced write.
			delay = time.Duration(b.WaitMS) * time.Millisecond
		}
		m.publish(doc, z.now, delay)
	}
	if m.watch != nil {
		out["observed"] = true
		out["watch"] = m.watch.Complete(z.now, b, z.connectionIdle(), z.watchOff())
	}
}

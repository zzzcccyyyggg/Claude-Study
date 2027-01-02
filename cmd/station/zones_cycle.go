package main

import (
	"context"
	"slices"
	"time"
	"wscompute/wxbridge"
)

type cycleRound struct {
	z      *zoneSession
	input  *bridgeTickInput
	sample cycleSample
	items  []row
	out    row
}

func (r *cycleRound) flush(force, hold bool) {
	z := r.z
	for _, v := range z.wechat.FlushPending(z.now, force, hold) {
		r.items = append(r.items, z.accept(v, ""))
	}
}

func (r *cycleRound) finish(b wxbridge.CycleStep) (row, error) {
	z := r.z
	l := &z.loop
	if b.ForceFlush {
		r.flush(true, false)
	}
	if b.ExitCode != 0 {
		l.restart = true
	}
	if r.input.Dispatch && b.Result == "running" && z.ingressReady() && z.wechat.Mode() == "auto" && !l.blocked {
		r.out["assistants"] = z.dispatchHeads(r.sample.collect)
	}
	if b.WriteStatus {
		l.status = z.loopStatus(b.State, z.now)
	}
	z.finishWatch(r.out, b)
	out := r.out
	if l.connection != nil {
		out["why"] = l.connection.active.Why
	}
	out["items"], out["state"], out["result"] = r.items, b.State, b.Result
	out["read"], out["exit_code"], out["wait_ms"] = b.Read, b.ExitCode, b.WaitMS
	out["prepared"], out["settle_ms"], out["recheck"] = b.Prepared, b.SettleMS, b.Recheck
	out["hold_before"], out["hold_after"] = b.HoldBefore, b.HoldAfter
	if b.Errors > 0 {
		out["errors"] = b.Errors
	}
	return out, nil
}

func (z *zoneSession) bridgeTick(ctx context.Context, t *bridgeTickInput, m *interruptedInput) (row, error) {
	s, e := z.sample(t)
	if e != nil {
		return nil, e
	}
	if m != nil && (s.frame == nil || s.frame.id != m.Capture) {
		return nil, errRestore
	}
	z.elapse(time.Duration(t.ElapsedMS) * time.Millisecond)
	z.publishPairing()
	z.expireStations()
	z.expireOffers()
	l := &z.loop
	if wait := z.pollWatch(); wait != nil {
		return wait, nil
	}
	z.observeConnection(t.Connection)
	l.serial++
	r := cycleRound{z: z, input: t, sample: s, items: []row{}, out: row{"action": "bridge-tick", "selection": "idle", "to": ""}}
	c := &l.cycle
	contacts := z.wechat.ChatState()
	rec, ok := z.manager.Get(z.comm)
	off := !ok || rec.State != "running" || !z.manager.BridgeEnabled(z.comm) || z.orcaRuntime.Down(z.comm)
	ready := z.ingressReady()
	boot := l.restart || l.told == nil
	if boot {
		if l.restart && !z.legacyModel {
			z.resetModels()
		}
		c.Start(z.now)
		l.restart = false
		l.roster = z.roster
		l.blocked = false
		l.told = map[string]string{}
		l.visits.Reset()
		l.current = ""
		l.snapshot = nil
		l.retryAt = time.Time{}
		if !z.legacyV33 && len(contacts) == 0 && l.connection == nil {
			// No chat is enabled by the installed profile. The idle
			// service does not require an explicit connection fixture.
			l.connection = &bridgeConnectionState{}
		}
		if x := l.connection; x != nil {
			*x = bridgeConnectionState{sample: x.sample, groups: map[string]time.Time{}}
			z.setConnection(z.probeConnection(ready))
		}
	}
	if z.connectionIdle() && !(boot && z.yield.Blocked() && !off) {
		return r.finish(z.idleConnection(off))
	}
	if !off && !z.yield.Blocked() && !ready && !l.blocked && (z.legacyV33 || len(contacts) != 0 || l.roster == z.roster) {
		if l.connection != nil {
			z.setConnection(z.probeConnection(false))
		} else {
			l.blocked = true
		}
	}
	if !off && !z.yield.Blocked() && z.now.Before(l.retryAt) {
		return r.finish(wxbridge.CycleStep{State: c.State(), Result: "backoff", WaitMS: (l.retryAt.Sub(z.now) + time.Millisecond - 1).Milliseconds()})
	}
	if !off && !z.legacyMode && !z.connectionIdle() {
		z.applyControlMode("")
	}
	z.wechat.SetReady(ready && !l.blocked)
	defer z.wechat.SetReady(ready)
	changed := s.frame != nil && (s.digest != l.screen || l.snapshot.Changed(s.frame.snap, false))
	waiting := slices.ContainsFunc(contacts, func(p wxbridge.ChatPeer) bool { return p.Waiting })
	manual := z.wechat.Mode() == "manual"
	restored := ready
	var candidate wxbridge.Connection
	if l.connection != nil && l.blocked && !off && !z.yield.Blocked() && c.RecheckDue(z.now) {
		candidate = z.probeConnection(ready)
		restored = candidate.Ready
	}
	b := c.Begin(z.now, wxbridge.CycleInput{
		Off: off, Yield: z.yield.Blocked(), Manual: manual, Blocked: l.blocked, Restored: restored, ConfigChanged: l.roster != z.roster || l.connection != nil && l.connection.sample.NoPeers,
		Waiting: waiting, Changed: changed, SnapshotError: t.Fault == "snapshot", Moved: t.Moved, Window: t.Window,
	})
	if b.Recheck && l.connection != nil && !restored && candidate.Why != "no-peers" {
		z.setConnection(candidate)
	}
	if b.FlushBefore {
		r.flush(false, b.HoldBefore)
	}
	// OutFiles has its own clock. Manual mode and an idle or held
	// desktop suppress delivery, not staging an already published file.
	// Reconstructing the prefix of an interrupted input is not a new poll.
	if manual && m == nil && b.ExitCode == 0 && z.outputs != nil && ready && !l.blocked {
		z.pollOutputs(ctx)
	}
	if b.Done {
		if b.Recheck && b.Result == "reload" && restored {
			text := "工作区已重新连通，离线期间的消息请重新发送。"
			if l.connection != nil {
				text = privateConnectedText
			}
			for _, p := range contacts {
				if member, told := l.told[p.Name]; told && (l.connection == nil || !p.Group) && p.Group == (member != "") && z.permitted(&zoneTurn{peer: p.Name, work: z.work, member: member}) {
					if n := z.bridgeNotice("connected", text, p.Name, p.Name, member, p.Agent, false); n != nil && l.connection != nil {
						n.connectionText = &nativeConnectionText{Kind: "connected"}
					}
				}
			}
		}
		return r.finish(b)
	}
	if t.Fault == "loop" {
		b = c.Failed(z.now)
		l.retryAt = z.now.Add(time.Duration(b.WaitMS) * time.Millisecond)
		return r.finish(b)
	}
	if z.outputs != nil && !manual && ready && !l.blocked {
		z.pollOutputs(ctx)
	}
	peers := z.wechat.ChatState()
	q := wxbridge.VisitInput{Current: l.current, OutboxTo: z.outboxPeer(), Idle: z.sendCount() == 0, HasSnapshot: c.HasSnapshot(), Paused: manual || !b.Select, ListChanged: s.list != l.list, Unread: s.unread, Mentions: s.mentions, Failed: t.Failed}
	baseline := false
	for i, p := range peers {
		if i == 0 && q.Current == "" {
			q.Current = p.Name
		}
		if p.Name == q.Current {
			baseline = p.Baseline
		}
		q.Idle = q.Idle && !p.Waiting
		q.Peers = append(q.Peers, wxbridge.VisitPeer{Name: p.Name, Group: p.Group, Baseline: p.Baseline})
	}
	// The very first observation of the selected chat is its own baseline.
	// Do not interrupt that observation to look for unvisited peers.
	first := !baseline && q.Current != "" && s.who == q.Current && !manual
	if first {
		q.Paused = true
	}
	unknown := s.frame != nil && s.who == ""
	if unknown && !t.Moving {
		q.Current = ""
		q.Paused = manual
	}
	pick, err := l.visits.Step(z.now, q)
	if err != nil {
		return r.finish(c.Failed(z.now))
	}
	if pick.Checked {
		l.list = s.list
	}
	if first {
		pick.Action, pick.Peer = "prime", s.who
	}
	r.out["selection"], r.out["to"] = pick.Action, pick.Peer
	switch pick.Action {
	case "prime":
		if s.who != pick.Peer || t.Moving {
			c.Primed()
			return r.finish(c.Finish(z.now))
		}
		c.Primed()
	case "switch-unread", "switch-visit":
		c.Switched(z.now)
		l.current = pick.Peer
		return r.finish(c.Finish(z.now))
	}
	if s.frame == nil {
		if !manual && (!l.blocked || l.connection != nil) {
			r.drain()
		}
		z.housekeep(r.out, t.FreeMB)
		return r.finish(c.Finish(z.now))
	}
	b = c.Observe(wxbridge.CycleScreen{Changed: changed || t.Moving, Moving: t.Moving, Idle: q.Idle, Unknown: unknown, Corrected: pick.Action == "switch-wanted"})
	if c.HasSnapshot() {
		l.screen, l.snapshot = s.digest, s.frame.snap
	}
	if b.Done {
		return r.finish(b)
	}
	if b.Read {
		l.current = s.who
		r.out["to"] = s.who
		frame, err := z.observeFrame(s.frame, t, b.SeenAt, m)
		if err != nil {
			return nil, err
		}
		if m != nil {
			// A recovery commits only the prefix. Invalidate the frame snapshot
			// so a later tick with the same screen can still process its suffix.
			c.Primed()
			frame["interrupted"] = true
			frame["flushed"] = r.items
			return frame, nil
		}
		r.out["alignment"] = frame["alignment"]
		items := frame["items"].([]row)
		r.items = append(r.items, items...)
		// A private realignment warning is not a handled bubble. After
		// an idle visit return to the previous chat, as on an empty read.
		handled := len(items) > 0 && (z.legacyV40 || s.frame.group || frame["alignment"] != "lost")
		if !z.legacyMessages && handled && items[len(items)-1]["action"] == "retry" {
			// A corrected copy changes neither the PNG nor its OCR lines.
			// Read the uncommitted suffix again on the next stable tick.
			c.Primed()
			b.HoldAfter = true
		}
		after, _ := l.visits.AfterRead(z.now, l.current, handled, t.Failed)
		if after.Action == "switch-back" {
			r.out["selection"], r.out["to"] = after.Action, after.Peer
			l.current = after.Peer
			c.Switched(z.now)
			b.HoldAfter = true
		}
		if after.ViaMention != "" && frame["alignment"] == "lost" && !s.frame.freshMention {
			z.notifyOffscreenMention(s.who)
		}
	}
	if b.FlushAfter {
		r.flush(false, b.HoldAfter)
	}
	if b.Drain && (!l.blocked || l.connection != nil) {
		r.drain()
	}
	if b.Housekeep {
		z.housekeep(r.out, t.FreeMB)
	}
	return r.finish(c.Finish(z.now))
}

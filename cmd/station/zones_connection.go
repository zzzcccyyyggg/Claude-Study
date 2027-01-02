package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"time"
	"unicode/utf8"

	"wscompute/wxbridge"
)

// A complete sample of the communication side. A missing list defaults to
// the managed workspace. An explicitly empty list must survive JSON replay.
type bridgeConnectionInput struct {
	Config       json.RawMessage `json:"config,omitempty"`
	Environments []string        `json:"environments"`
	NoPeers      bool            `json:"no_peers,omitempty"`
	Restart      bool            `json:"restart,omitempty"`
	legacy       bool
}

type bridgeConnectionState struct {
	sample                      bridgeConnectionInput
	active                      wxbridge.Connection
	customTargets               bool
	applied                     nativeTargetSettings
	toldAt, idleNext, idleWrite time.Time
	groups                      map[string]time.Time
}

func (z *zoneSession) validConnection(in *bridgeConnectionInput) bool {
	if in == nil {
		return true
	}
	if z.cli != nil || len(in.Config) > 16<<10 || len(in.Environments) > 64 {
		return false
	}
	for _, name := range in.Environments {
		if name == "" || len(name) > 128 || !utf8.ValidString(name) || restrictedContent([]byte(name)) {
			return false
		}
	}
	return len(in.Config) == 0 || json.Valid(in.Config) && !restrictedJSON(in.Config) &&
		nativeUnique(json.NewDecoder(bytes.NewReader(in.Config)), 0, false)
}

func (z *zoneSession) connectionDown() bool {
	return z.zoneRoute != nil && z.loop.connection != nil && z.loop.blocked
}

func (z *zoneSession) connectionIdle() bool {
	return z.connectionDown() && z.loop.connection.active.Why == "no-peers"
}

func (z *zoneSession) observeConnection(in *bridgeConnectionInput) {
	if in == nil {
		return
	}
	l := &z.loop
	if l.connection == nil || in.Restart {
		l.connection = &bridgeConnectionState{}
		l.restart = l.told != nil
	}
	s := *in
	s.legacy = z.legacyConnection
	s.Environments = slices.Clone(s.Environments)
	s.Config = bytes.Clone(s.Config)
	s.Restart = false
	l.connection.sample = s
}

func (z *zoneSession) probeConnection(ready bool) wxbridge.Connection {
	s := z.loop.connection.sample
	env := s.Environments
	if env == nil {
		env = []string{z.work}
	}
	contacts := json.RawMessage(z.roster)
	if s.NoPeers {
		contacts = json.RawMessage(`{"contacts":[],"private":false,"group":false}`)
	}
	home := ""
	if target, ok := z.manager.Get(z.work); ok && target.User != "" {
		home = "/home/" + target.User
	}
	connect := wxbridge.Connect
	// A stored sample retains its original meaning until an explicit new
	// observation replaces it, even after a worker restarts.
	if z.legacyConnection || s.legacy {
		connect = wxbridge.ConnectLegacy
	}
	v := connect(wxbridge.ConnectionInput{TargetHome: home, Config: s.Config, Contacts: contacts, Slots: z.wechat.ExportSlots(), Workspace: z.work, Environments: env})
	if v.Ready && !ready {
		v.Ready = false
		v.Why = "no-orca"
		v.Text = wxbridge.ConnectionText(v.Why)
	}
	// A partially submitted turn stays on its original target. Recovery
	// requires the pinned selector until the owner collects or cancels it.
	if v.Ready {
		for _, p := range z.queue.Pending() {
			turn := z.turns[p.ID]
			old, ok := z.terminalTrees[p.Session]
			if ok && old.changed(v) || turn != nil && turn.chat != nil && turn.chat.changed(v) {
				v.Ready = false
				v.Why = "bad-targets"
				v.Text = wxbridge.ConnectionText(v.Why)
				break
			}
		}
	}
	return v
}

type terminalTree struct{ agent, thread, selector, engine, attach string }

func (z *zoneSession) chatEngine(name, thread string) string {
	if x := z.loop.connection; x != nil && x.active.Ready && thread == "ext-"+name {
		if s, ok := x.active.Targets.Chat(name); ok {
			return s.Engine
		}
	}
	return name
}

func (t terminalTree) changed(v wxbridge.Connection) bool {
	if !t.sameTarget(v) {
		return true
	}
	if t.attach != "" && t.keepForAttach(v) {
		return false
	}
	s, e := v.Targets.Select(t.agent, t.thread)
	return e != nil || s != t.selector
}

func (z *zoneSession) setConnection(v wxbridge.Connection) {
	if v.Ready {
		for session, t := range z.terminalTrees {
			if !t.changed(v) || t.keepForAttach(v) {
				continue
			}
			// The worker pins each session even after its receipt is
			// released. Rebuild the affected idle panes and its pipe.
			z.closeAssistant()
			z.backend.Relaunch(session, true)
			z.fixture.Relaunch(session, true)
			delete(z.terminalTrees, session)
			delete(z.terminalOwners, session)
			delete(z.dispatch.lastReply, t.thread)
		}
	}
	z.loop.connection.active = v
	z.loop.connection.rememberTargets()
	z.loop.blocked = !v.Ready
	z.wechat.SetConnection(v)
	if v.Ready && v.OutAuto != nil {
		z.outbound.SetAutomatic(*v.OutAuto)
	}
}

// The idle service never opens a chat, flushes input or tries a delivery.
// Its five-second poll and ten-second status write are independent.
func (z *zoneSession) idleConnection(off bool) wxbridge.CycleStep {
	x := z.loop.connection
	b := wxbridge.CycleStep{State: "not-ready", Result: "idle", Done: true}
	switch {
	case z.now.Before(x.idleNext):
		b.WaitMS = (x.idleNext.Sub(z.now) + time.Millisecond - 1).Milliseconds()
	case off:
		b.Result, b.ExitCode = "off", 3
	case z.loop.roster != z.roster || !x.sample.NoPeers && (z.legacyV33 || len(z.wechat.ChatState()) > 0):
		b.Result, b.ExitCode = "reload", 4
	default:
		if x.idleNext.IsZero() {
			b.Result = "not-ready"
		}
		if !z.now.Before(x.idleWrite) {
			b.WriteStatus = true
			x.idleWrite = z.now.Add(10 * time.Second)
		}
		x.idleNext = z.now.Add(5 * time.Second)
		b.WaitMS = 5000
	}
	return b
}

func (z *zoneSession) connectionMessage(r *wxbridge.Result) {
	if !z.connectionDown() || z.connectionIdle() || r.Peer == "" {
		return
	}
	l := &z.loop
	x := l.connection
	switch {
	case r.Command == "resume" && r.Action == "reply":
		r.Reply = "已恢复。不过微信桥还没连上工作区，发的话转不过去：" + x.active.Text
	case !z.legacyConnection && (r.Reason == "not-member" || r.Reason == "no-sender"):
		// The group handler observes arrival before checking membership.
		// Rejected senders never consume the group's reminder interval.
		z.dispatch.lastIn = z.now
		return
	case r.Reason != "not-ready":
		return
	case r.Sender != "":
		z.dispatch.lastIn = z.now
		if at, ok := x.groups[r.Peer]; ok && l.cycle.ElapsedSeconds(z.now, at) < time.Minute.Seconds() {
			return
		}
		x.groups[r.Peer] = z.now
		r.Reply = r.Sender + "：微信桥还没连上工作区，这条没有转过去，等一会儿再发"
	default:
		z.dispatch.lastIn = z.now
		if _, ok := l.told[r.Peer]; ok && l.cycle.ElapsedSeconds(z.now, x.toldAt) < time.Minute.Seconds() {
			return
		}
		l.told[r.Peer] = ""
		x.toldAt = z.now
		r.Reply = "微信桥还没连上工作区，这条没有转过去：" + x.active.Text
	}
	r.Action, r.ReplyTo = "reply", r.Peer
	n := z.bridgeNotice("not-ready", r.Reply, r.Peer, r.Peer, r.Sender, r.Agent, false)
	if n != nil && r.Sender == "" {
		n.connectionText = &nativeConnectionText{Kind: "not-ready", Why: x.active.Why, Resume: r.Command == "resume"}
	}
}

// While disconnected a status reply can reach only the original chat.
// It cannot release ordinary replies, file claims or redirected notices.
func (z *zoneSession) connectionNotice() (int, *zoneTurn, error) {
	if z.ingressReady() && !z.connectionIdle() && z.wechat.Mode() == "auto" {
		for i, n := range z.dispatch.notes {
			if (n.kind == "not-ready" || n.kind == "connected") && n.peer == n.to &&
				!n.needsFiles && n.file == nil && n.attachment == nil &&
				z.permitted(&zoneTurn{peer: n.peer, work: z.work, member: n.member}) {
				return i, nil, nil
			}
		}
	}
	return -1, nil, errNoTurn
}

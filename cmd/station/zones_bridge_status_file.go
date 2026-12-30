package main

import (
	"strconv"
	"time"

	"wscompute/wxbridge"
)

// bridgeFilePeer is deliberately anonymous. Disk queue keys use the position
// in the current roster, not the persistent slot or the display name.
type bridgeFilePeer struct {
	group   bool
	agent   string
	pending map[string]int
}

type bridgeFileSnapshot struct {
	state, why           string
	now, lastIn, lastOut time.Time
	peers                []bridgeFilePeer
	selected, sendq      int
	manual, contactsBad  bool
	notes                []string
	timing               *wxbridge.Timing
}

func bridgeFileUnix(at time.Time) any {
	if at.IsZero() {
		return nil
	}
	return at.Unix()
}

// document implements the status.json envelope, separate from the existing
// snake_case bridge-status event and its ten-second polling cache.
func (s bridgeFileSnapshot) document() row {
	queued := map[string]int{}
	out := row{
		"version": "D5", "state": s.state, "updatedAt": s.now.Unix(), "why": nil,
		"current": nil, "lastIn": nil, "lastOut": nil, "queued": queued, "sendq": 0,
		"notes": []string{}, "contacts": 0, "groups": 0, "contactsBad": false,
		"manual": s.manual, "timing": nil,
	}
	if len(s.peers) == 0 {
		// The no-roster idle path writes a number, not an empty target map.
		if s.state != "off" {
			out["state"], out["why"], out["queued"] = "not-ready", "no-peers", 0
		}
		return out
	}
	if s.why != "" {
		out["why"] = s.why
	}
	contacts := 0
	for i, p := range s.peers {
		if !p.group {
			contacts++
		}
		if i == s.selected && p.agent != "" {
			out["current"] = p.agent
		}
		prefix := ""
		if len(s.peers) > 1 {
			prefix = strconv.Itoa(i+1) + "-"
		}
		for k, n := range p.pending {
			queued[prefix+k] = n
		}
	}
	out["contacts"], out["groups"], out["contactsBad"] = contacts, len(s.peers)-contacts, s.contactsBad
	out["lastIn"], out["lastOut"] = bridgeFileUnix(s.lastIn), bridgeFileUnix(s.lastOut)
	out["sendq"] = s.sendq
	out["notes"] = append([]string{}, s.notes[max(0, len(s.notes)-3):]...)
	if t := s.timing; t != nil {
		timing := row{"ack": t.Ack, "at": t.At}
		if t.Read != nil {
			timing["read"] = *t.Read
		}
		if t.Send != nil {
			timing["send"] = *t.Send
		}
		out["timing"] = timing
	}
	return out
}

// bridgeStatusFile is a forced snapshot of the selected allocation. The
// caller controls persistence. No tick, roster activation or delivery occurs.
func (z *zoneSession) bridgeStatusFile() row {
	s := bridgeFileSnapshot{state: "off", now: z.now}
	if z.zoneRoute == nil || z.wechat == nil {
		return s.document()
	}
	s.manual = z.wechat.Mode() == "manual"
	s.lastIn, s.lastOut = z.dispatch.lastIn, z.dispatch.lastOut
	s.sendq, s.notes, s.timing = z.sendCount(), z.delivery.problems, z.delivery.timing
	c, ok := z.manager.Get(z.comm)
	off := !ok || c.State != "running" || !c.Components["wxbridge"] || !c.Components["desktop"] || z.orcaRuntime.Down(z.comm)
	blocked := z.loop.blocked || !off && (!z.runtimeReady(z.comm, z.work) || z.manager.Authorize(z.comm, z.work) != nil)
	if blocked {
		// Only one managed pairing is possible in this host. Do not treat
		// a missing environment as a corrupt user configuration.
		s.why = "no-orca"
		if x := z.loop.connection; x != nil && z.loop.blocked {
			s.why = x.active.Why
			if z.connectionIdle() {
				s.state = "not-ready"
				return s.document()
			}
		}
	}
	s.state = z.loop.cycle.State()
	switch {
	case off:
		s.state = "off"
	case z.yield.Blocked():
		s.state = "diag"
	case s.state == "no-window" || s.state == "logged-out" || s.state == "needs-calibration" || s.state == "wrong-chat":
		// A failing window can mask a manual pause, but never its flag.
	case s.manual:
		s.state = "paused"
	case blocked:
		s.state = "not-ready"
	case s.state == "paused" || s.state == "not-ready":
		s.state = "running"
	}
	counts := map[string]int{}
	if !blocked {
		for _, req := range z.queue.Pending() {
			if req.Workspace == z.work {
				counts[req.Sender]++
			}
		}
	}
	for i, p := range z.wechat.ChatState() {
		if p.Name == z.loop.current {
			s.selected = i
		}
		peer := bridgeFilePeer{group: p.Group}
		if !blocked {
			peer.agent = p.Agent
			peer.pending = map[string]int{}
			// The original group dispatcher initializes both defaults. The
			// simulator authorizes only its selected target for actual work.
			if p.Group {
				peer.pending["claude"], peer.pending["codex"] = 0, 0
			}
			for _, t := range z.wechat.DispatchTargets(p.Name) {
				peer.pending[t.Agent] = counts[t.Thread]
			}
		}
		s.peers = append(s.peers, peer)
	}
	return s.document()
}

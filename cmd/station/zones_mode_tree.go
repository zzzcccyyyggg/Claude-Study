package main

import (
	"errors"
	"math"

	"wscompute/workspace"
	"wscompute/wxbridge"
)

// Only typed fields used by a poll survive restart. No paths, input JSON
// or arbitrary error text from the live directory enter the transcript.
type modeReading struct {
	Comm       string
	Allocation uint32
	Manual     bool
	Have       bool
	Last       int64
	Mode       string
	Seq        int64
	Failure    string
}

// A retained home has no live bridge or management request. Keep just the
// files produced by the retired bridge until its home is explicitly removed.
type keptMode struct {
	user      string
	state     wxbridge.SavedMode
	heartbeat []byte
}

func (k keptMode) restore(tree *wxbridge.ModeTree) error {
	s := k.state
	if s.Manual && tree.SetPause(k.user, true) != nil ||
		s.HaveSequence && (s.Sequence > math.MaxInt64 || tree.SaveSequence(k.user, int64(s.Sequence)) != nil) ||
		k.heartbeat != nil && tree.Publish(k.user, k.heartbeat) != nil {
		return wxbridge.ErrStoreUnsafe
	}
	return nil
}

// The desktop command observes the local flag, without reading a pending
// management request. A status query must never mutate a bridge or record.
func (z *zoneSession) desktopPause(q zoneInput) (wxbridge.PauseResult, error) {
	m := z.modeRead
	if z.hasModeTree() {
		paused, err := z.homes.modes.Pause(z.homes.users[z.comm])
		if err != nil {
			return wxbridge.PauseResult{}, wxbridge.ErrStoreUnsafe
		}
		if isPauseStatus(q.Params) {
			var view wxbridge.Bridge
			view.RestoreMode(wxbridge.SavedMode{Manual: paused})
			return view.PauseCommand(q.Params, q.Answer), nil
		}
		m = &modeReading{Comm: z.comm, Allocation: z.allocation, Manual: paused}
		z.modeRead = m
	}
	if m != nil {
		if m.Comm != z.comm || m.Allocation != z.allocation || z.modeUsed {
			return wxbridge.PauseResult{}, errRestore
		}
		z.modeUsed = true
		state := z.wechat.SavedMode()
		if state.Manual != m.Manual {
			state.Manual = m.Manual
			z.wechat.RestoreMode(state)
		}
	}
	return z.wechat.PauseCommand(q.Params, q.Answer), nil
}

func (m *modeReading) fresh() bool {
	return m.Mode != "" && (!m.Have || m.Seq > m.Last)
}

func (m *modeReading) valid(fault string) bool {
	if m.Allocation >= 1<<24 || m.Last < 0 || !m.Have && m.Last != 0 || m.Seq < 0 ||
		(m.Mode == "" && m.Seq != 0 || m.Mode != "" && m.Mode != "manual" && m.Mode != "auto") {
		return false
	}
	if !m.fresh() {
		return m.Failure == ""
	}
	if fault == "pause-error" {
		return m.Failure == "pause-error"
	}
	if fault == "sequence-error" {
		return m.Failure == "pause-error" || m.Failure == "sequence-error"
	}
	return m.Failure == "" || m.Failure == "pause-error" || m.Failure == "sequence-error"
}

func (rec zoneRecord) validModeReading() bool {
	if rec.Request.Interrupted != nil && rec.Request.Interrupted.Mode != nil {
		if rec.Revision < 30 || rec.Request.Op != "lost-input" || rec.Mode != nil {
			return false
		}
	}
	if rec.Mode == nil {
		return true
	}
	if rec.Revision < 30 {
		return false
	}
	switch rec.Request.Op {
	case "bridge-tick", "message", "observe":
		return rec.Mode.valid("")
	case "mode-poll":
		return rec.Mode.valid(rec.Request.Mode)
	case "bridge-pause":
		m := rec.Mode
		return !isPauseStatus(rec.Request.Params) && m.valid("") && m.Mode == "" && !m.Have
	}
	return false
}

func (z *zoneSession) hasModeTree() bool { return z.homes != nil && z.homes.modes != nil }

// Restore a fresh runtime tree only after replay has accepted the entire
// session. A requested mode, the current pause flag and the last receipt
// can legitimately represent three different points in time.
func (z *zoneSession) restoreModeTree(h *heartbeatHomes) error {
	for _, c := range z.manager.List() {
		if c.Role != workspace.Comm {
			continue
		}
		if c.State == "destroyed" {
			if c.HomeKept {
				h.users[c.ID] = c.User
				h.retired[c.ID] = true
				if kept, ok := z.keptModes[c.ID]; ok && kept.user == c.User {
					if err := kept.restore(h.modes); err != nil {
						return err
					}
				}
			}
			continue
		}
		h.users[c.ID] = c.User
		req := z.requestedMode(c.ID)
		if req.mode != "" && h.modes.Request(c.ID, req.mode, req.seq) != nil {
			return wxbridge.ErrStoreUnsafe
		}
		if route := z.routes[c.ID]; route != nil {
			k := keptMode{user: c.User, state: route.wechat.SavedMode()}
			if err := k.restore(h.modes); err != nil {
				return err
			}
		}
	}
	return nil
}

// Both code paths feed the same in-memory state transition. Only a live
// poll can touch disk. Consume a recorded observation exactly once.
func (z *zoneSession) applyModeFile(fault string) string {
	if z.modeUsed {
		return "invalid"
	}
	m := z.modeRead
	if m == nil {
		h := z.homes
		user := h.users[z.comm]
		mode, seq, _ := h.modes.ReadRequest(z.comm)
		manual, last, have, err := h.modes.State(user)
		// An inaccessible flag cannot silently resume a paused chat.
		if err != nil {
			s := z.wechat.SavedMode()
			manual, last, have = s.Manual, int64(s.Sequence), s.HaveSequence
		}
		if paused, e := h.modes.Pause(user); e != nil {
			manual = z.wechat.Mode() == "manual"
		} else {
			manual = paused
		}
		m = &modeReading{Comm: z.comm, Allocation: z.allocation, Manual: manual, Have: have, Last: last, Mode: mode, Seq: seq}
		if m.fresh() {
			switch {
			case fault == "pause-error" || h.modes.SetPause(user, mode == "manual") != nil:
				m.Failure = "pause-error"
			case fault == "sequence-error" || h.modes.SaveSequence(user, seq) != nil:
				m.Failure = "sequence-error"
			}
		}
		z.modeRead = m
	}
	if m.Comm != z.comm || m.Allocation != z.allocation || !m.valid(fault) {
		return "invalid"
	}
	z.modeUsed = true
	state := z.wechat.SavedMode()
	if state.Manual != m.Manual || state.HaveSequence != m.Have || state.Sequence != uint64(m.Last) {
		state.Manual, state.Sequence, state.HaveSequence = m.Manual, uint64(m.Last), m.Have
		z.wechat.RestoreMode(state)
	}
	z.storeMode(z.comm, m.Mode, m.Seq)
	if m.Mode == "" {
		return "absent"
	}
	return z.wechat.ApplyModeRequest(m.Mode, uint64(m.Seq), m.Failure)
}

var errModeWrite = errors.New("通信区模式文件未能同步，请从已保存的会话重新启动")

// A desktop or chat action can follow a management request in the same
// round. It owns the pause flag only. Do not consume the sequence twice.
func (z *zoneSession) finishModeFile(q zoneInput, before string) error {
	h := z.homes
	for id, user := range h.users {
		c, ok := z.manager.Get(id)
		if ok && c.Role == workspace.Comm && c.State != "destroyed" && c.User == user {
			continue
		}
		if ok && c.State == "destroyed" && c.HomeKept && c.User == user {
			if !h.retired[id] && h.modes.ClearRequest(id) != nil {
				return errModeWrite
			}
			h.retired[id] = true
			continue
		}
		if h.modes.Reset(id, user) != nil {
			return errModeWrite
		}
		delete(h.users, id)
		delete(h.retired, id)
		delete(h.written, user)
	}
	for _, c := range z.manager.List() {
		if c.Role == workspace.Comm && c.State != "destroyed" {
			h.users[c.ID] = c.User
		}
	}
	if z.wechat == nil {
		return nil
	}
	switch q.Op {
	case "mode":
		user := h.users[z.comm]
		if h.modes.Request(z.comm, q.Mode, int64(q.Sequence)) != nil ||
			h.modes.SetPause(user, q.Mode == "manual") != nil ||
			h.modes.SaveSequence(user, int64(q.Sequence)) != nil {
			return errModeWrite
		}
		return nil
	case "bridge-tick", "message", "observe", "bridge-pause":
		paused := before == "manual"
		if m := z.modeRead; m != nil {
			paused = m.Manual
			if m.fresh() && m.Failure != "pause-error" {
				paused = m.Mode == "manual"
			}
		}
		manual := z.wechat.Mode() == "manual"
		if paused != manual && h.modes.SetPause(h.users[z.comm], manual) != nil {
			return errModeWrite
		}
	}
	return nil
}

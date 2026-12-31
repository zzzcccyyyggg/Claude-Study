package main

import (
	"context"
	"reflect"
	"time"
	"wscompute/wxbridge"
)

// Direct messages need only a short preview. A screen also needs the
// original synthetic frame so that its preceding bubbles can be replayed.
type interruptedInput struct {
	Mode    *modeReading          `json:"mode,omitempty"`
	Tick    *bridgeTickInput      `json:"tick,omitempty"`
	Mark    wxbridge.InflightMark `json:"mark"`
	ID      string                `json:"id"`
	Written time.Time             `json:"written"`
	Expired bool                  `json:"expired,omitempty"`
	Capture string                `json:"capture,omitempty"`
	Bubble  int                   `json:"bubble,omitempty"`
	Panel   *panelInput           `json:"panel,omitempty"`
}

func (z *zoneSession) saveInput(m *interruptedInput) error {
	m.Mode = z.modeRead
	m.Written = time.Now().UTC()
	// Reserve the longest recovery record, including an expired marker.
	m.Expired = true
	q := zoneInput{Op: "lost-input", Interrupted: m}
	if sensitiveEvent(q) {
		return errHistorySensitive
	}
	if !z.roomForRecovery("", q) {
		return errHistoryCapacity
	}
	m.Expired = false
	snap, err := z.history.checkpoint()
	if err != nil {
		return err
	}
	record := savedZones{Version: 2, Snapshot: snap["snapshot"].([]byte), Incoming: m}
	record.Checksum = record.checksum()
	return z.store.Save("session.json", record)
}

func (z *zoneSession) restoreInput(m *interruptedInput) error {
	if m.Written.IsZero() || m.Expired {
		return errRestore
	}
	// Sample elapsed time once. Later replays never consult the host clock.
	m.Expired = time.Since(m.Written) > 24*time.Hour
	q := zoneInput{Op: "lost-input", Interrupted: m}
	if sensitiveEvent(q) || !z.roomForRecovery("", q) {
		return errRestore
	}
	out, err := z.consumeInput(m)
	if err != nil {
		return err
	}
	z.history.append(zoneRecord{Dispatch: true, Revision: zoneRevision, Request: q, Result: rowHash(out)})
	return nil
}

func (z *zoneSession) lostInput(q zoneInput) (row, error) {
	if !z.replaying || z.legacyDelivery || q.Interrupted == nil || !reflect.DeepEqual(q, zoneInput{Op: "lost-input", Interrupted: q.Interrupted}) {
		return nil, errRestore
	}
	return z.consumeInput(q.Interrupted)
}

func (z *zoneSession) consumeInput(m *interruptedInput) (row, error) {
	if z.wechat == nil || !z.ingressReady() || m.Written.IsZero() || m.Tick == nil && m.Mark.T != z.now.Unix() {
		return nil, errRestore
	}
	out := row{"action": "input-interrupted", "id": m.ID, "notified": false}
	if m.Mode != nil {
		if !m.Mode.valid("") || z.modeRead != nil {
			return nil, errRestore
		}
		z.modeRead, z.modeUsed = m.Mode, false
		defer func() { z.modeRead, z.modeUsed = nil, false }()
		if m.Tick == nil && m.Panel == nil {
			z.pollControlMode("")
		}
	}
	if m.Tick != nil {
		if m.Panel != nil || m.Capture == "" {
			return nil, errRestore
		}
		prefix, err := z.bridgeTick(context.Background(), m.Tick, m)
		// observeFrame validates the complete mark at frame entry. A file
		// in the prefix can advance the simulated clock before this return.
		if err != nil || prefix["interrupted"] != true {
			return nil, errRestore
		}
		out["prefix"] = prefix
	} else if m.Panel != nil {
		prefix, err := z.panelPrefix(m.Capture, m.Panel, m)
		if err != nil {
			return nil, err
		}
		out["prefix"] = prefix
	} else if m.Capture != "" || m.Bubble != 0 || len(m.ID) > 96 {
		return nil, errRestore
	}
	if m.Mode != nil && !z.modeUsed || !z.wechat.ConsumeInflight(m.Mark, m.ID) {
		return nil, errRestore
	}
	if m.Expired {
		return out, nil
	}
	out["notified"] = z.notifyIntake(z.wechat.RecoverInflight(z.now, m.Mark))
	return out, nil
}

func (z *zoneSession) notifyIntake(notice wxbridge.InflightNotice) bool {
	z.noteProblem(notice.Problem)
	agent := ""
	if notice.Group {
		if rec, ok := z.manager.Get(z.comm); ok {
			for _, g := range rec.Groups {
				if g.Name == notice.Peer {
					agent = g.Agent
					break
				}
			}
		}
	}
	before := z.dispatch.sequence
	z.bridgeNotice(notice.Problem, notice.Text, notice.To, notice.Peer, notice.Sender, agent, false)
	return z.dispatch.sequence != before
}

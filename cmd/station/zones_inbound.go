package main

import (
	"bytes"
	"context"
	"time"
	"wscompute/wxbridge"
)

// The inbox survives a task but is retired with its communication allocation.
type zoneIntake struct {
	z     *zoneSession
	route *zoneRoute
}

func (z *zoneSession) bindIntake() {
	// The same bridge may process an old snapshot and then a new capture.
	// Bind per operation so upgraded sessions use the live copy policy.
	z.wechat.SetLegacyMediaRetry(z.legacyV25)
	z.wechat.SetLegacyMediaArrival(z.legacyV26)
	z.wechat.SetLegacyCopyEvidence(z.legacyV34)
	z.wechat.SetLegacyScreenClock(z.legacyV40)
	if z.legacyInbound {
		z.wechat.SetIntake(nil)
		return
	}
	z.wechat.SetIntake(zoneIntake{z, z.zoneRoute})
}

func (s zoneIntake) Configured() bool {
	return s.route == s.z.zoneRoute && s.z.manager.AuthorizeFiles(s.route.comm, s.route.work) == nil
}

func (s zoneIntake) WaitForFile(ms int) time.Time {
	z := s.z
	if ms > 0 {
		z.elapse(time.Duration(ms) * time.Millisecond)
		z.expireStations()
		z.expireOffers()
	}
	return z.now
}

func (s zoneIntake) PutInbound(peer string, f wxbridge.Attachment) string {
	return s.put(peer, f, time.Time{})
}

// A nonzero stamp restores an already committed file. Only the dedicated
// inbox sees this clock. It never advances time or emits a second receipt.
func (s zoneIntake) put(peer string, f wxbridge.Attachment, stamp time.Time) string {
	if !s.Configured() {
		return "not-configured"
	}
	if s.route.inbox == nil {
		server, e := s.z.newTransfer(func() time.Time {
			if !s.route.inboxStamp.IsZero() {
				return s.route.inboxStamp
			}
			return s.z.now
		})
		if e != nil {
			return "unreachable"
		}
		s.route.inbox = server
	}
	server := s.route.inbox
	client := server.Client(func() error {
		if !s.Configured() {
			return errNoTurn
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.route.inboxStamp = stamp
	defer func() { s.route.inboxStamp = time.Time{} }()
	result, err := client.Put(ctx, f.Name, f.Data)
	if err != nil {
		return err.Error()
	}
	if result == "stored" {
		if s.route.inboxTimes == nil {
			s.route.inboxTimes = map[string]time.Time{}
		}
		at := stamp
		if at.IsZero() {
			at = s.z.now
		}
		s.route.inboxTimes[f.Name] = at
	}
	got, err := server.Input(f.Name)
	if err != nil || !bytes.Equal(got, f.Data) {
		return "unreachable"
	}
	if stamp.IsZero() {
		s.z.recordFile(peer, f.Name, "received", true)
	}
	return ""
}

// Read a committed snapshot, never perform a second PUT on a flush.
// Retain duplicate references in the prompt, but stage each input once.
func (z *zoneSession) attachInput(t *zoneTurn, f wxbridge.Attachment, staged bool) error {
	if !staged {
		return z.upload(t, f)
	}
	if z.inbox == nil || z.manager.AuthorizeFiles(z.comm, t.work) != nil {
		return errNoTurn
	}
	data, err := z.inbox.Input(f.Name)
	if err != nil || !bytes.Equal(data, f.Data) {
		return errNoTurn
	}
	for _, other := range t.inputs {
		if other.Name == f.Name {
			if !bytes.Equal(other.Data, data) {
				return errNoTurn
			}
			return nil
		}
	}
	if _, err := z.transport(t); err != nil {
		return err
	}
	t.inputs = append(t.inputs, labFile{Name: f.Name, Data: data})
	return nil
}

// Only events carrying input bytes get the larger JSONL envelope.
// History and station storage limits remain independent.
func (q zoneInput) carriesFile() bool {
	has := func(e wxbridge.Event) bool {
		return e.Attachment != nil && len(e.Attachment.Data) > 0 || e.Fetch != nil && len(e.Fetch.Data) > 0
	}
	panel := q.Panel
	switch q.Op {
	case "message":
		return q.Message != nil && has(*q.Message)
	case "observe":
	case "bridge-tick":
		if q.Tick == nil {
			return false
		}
		if v := q.Tick.Screen; v != nil {
			for _, e := range v.Rows {
				if has(e) {
					return true
				}
			}
		}
		panel = q.Tick.Panel
	default:
		return false
	}
	if panel != nil {
		for _, v := range panel.Evidence {
			if v.Fetch != nil && len(v.Fetch.Data) > 0 {
				return true
			}
		}
	}
	return false
}

// Through v34 retry_copy could only resolve a conflict with a nonempty
// first copy. Reject a newly supplied second observation under an old
// revision even if its bubble would be ignored during screen alignment.
func (q zoneInput) retriesMissingCopy() bool {
	if e := q.Message; e != nil && e.RetryCopy != nil && e.Copied == "" {
		return true
	}
	panel, tick := q.Panel, q.Tick
	if i := q.Interrupted; i != nil {
		panel, tick = i.Panel, i.Tick
	}
	if tick != nil {
		panel = tick.Panel
		if screen := tick.Screen; screen != nil {
			for _, e := range screen.Rows {
				if e.RetryCopy != nil && e.Copied == "" {
					return true
				}
			}
		}
	}
	if panel != nil {
		for _, e := range panel.Evidence {
			if e.RetryCopy != nil && e.Copied == "" {
				return true
			}
		}
	}
	return false
}

// An OCR label can describe a file bubble. Copy evidence is either a
// snapshot or text, and cannot represent both at the same time.
func (q zoneInput) ambiguousSnapshot() bool {
	mixed := func(e wxbridge.Event) bool {
		return e.RetryCopy != nil && !e.ValidTextEvidence() || e.Attachment != nil && (e.Copied != "" || e.Notified != "")
	}
	if q.Message != nil && mixed(*q.Message) {
		return true
	}
	if q.Tick != nil && q.Tick.Screen != nil {
		for _, e := range q.Tick.Screen.Rows {
			if mixed(e) {
				return true
			}
		}
	}
	return false
}

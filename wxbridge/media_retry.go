package wxbridge

import (
	"crypto/sha256"
	"time"
)

const mediaCopyWaitMS = 1500

// A live UI would try again in the same call. For split observations,
// bound the lifetime of the one unresolved copy to a minute of lab time.
// The marker contains neither clipboard bytes nor readable OCR.
type mediaCopyRetry struct {
	peer    *route
	id      string
	index   int
	ocr     [sha256.Size]byte
	since   time.Time
	arrived time.Time
	tail    []mediaArrival
}

// Only visible, uncommitted rows can inherit a caption timestamp. Copy
// evidence and capture IDs may change on a reread, but the visible sequence
// must match exactly, including right-hand bubbles between incoming ones.
type mediaArrival struct {
	at    time.Time
	hash  [sha256.Size]byte
	left  bool
	media bool
}

func (m *mediaCopyRetry) remember(rows []bubble, events []Event, at time.Time, previous []time.Time) {
	for i := m.index + 1; i < len(rows); i++ {
		seen := at
		if i < len(previous) && !previous[i].IsZero() && previous[i].Before(seen) {
			seen = previous[i]
		}
		m.tail = append(m.tail, mediaArrival{at: seen, hash: sha256.Sum256([]byte(rows[i].text)),
			left: rows[i].side == "L", media: events[i].Media})
	}
}

func (m *mediaCopyRetry) arrivals(rows []bubble, events []Event, now time.Time) []time.Time {
	if len(m.tail) == 0 || now.Before(m.since) || now.Sub(m.since) >= time.Minute {
		return nil
	}
	times := make([]time.Time, min(len(rows), m.index+1+len(m.tail)))
	for i := m.index + 1; i < len(times); i++ {
		x := m.tail[i-m.index-1]
		if x.left != (rows[i].side == "L") || x.media != events[i].Media ||
			x.hash != sha256.Sum256([]byte(rows[i].text)) || now.Sub(x.at) >= time.Minute {
			break
		}
		times[i] = x.at
	}
	return times
}

// SetLegacyMediaArrival preserves the later caption timestamp when replaying
// revisions through v26. A still-open observation can continue after upgrade.
func (b *Bridge) SetLegacyMediaArrival(legacy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.legacyMediaArrival = legacy
}

// SetLegacyMediaRetry retains immediate failure for histories through v25.
func (b *Bridge) SetLegacyMediaRetry(legacy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.legacyMediaRetry = legacy
	if legacy {
		b.mediaRetry = nil
	}
}

func (b *Bridge) setChatMode(mode string) {
	if mode != b.mode {
		b.mediaRetry = nil
	}
	b.mode = mode
}

func (b *Bridge) selectMediaPeer(p *route) {
	if b.mediaRetry != nil && b.mediaRetry.peer != p {
		b.mediaRetry = nil
	}
}

func (m *mediaCopyRetry) matches(p *route, e Event, index int, now time.Time) bool {
	if m == nil || m.peer != p || m.index != index || now.Before(m.since) || now.Sub(m.since) >= time.Minute {
		return false
	}
	// Only the screen reader supplies an index. A direct caller cannot
	// change the matching rule by choosing an ID that looks like a capture.
	if index < 0 && (m.id != "" || e.ID != "") {
		return m.id == e.ID
	}
	return (e.Media || e.hasFile()) && m.ocr == sha256.Sum256([]byte(e.OCR))
}

// copyMedia runs only for an active private conversation. A file snapshot
// (including a damaged file or a download error) is already a copy result.
// A missing copy and a failed download have different retry policies.
func (b *Bridge) copyMedia(at, captionAt time.Time, p *route, e Event, r Result, index int, previous *mediaCopyRetry) (Result, bool) {
	if previous == nil && !e.Media {
		return r, false
	}
	now := at
	if previous != nil && b.intake != nil {
		// A frame may carry the earlier arrival time of the same bubble.
		if sampled := b.intake.WaitForFile(0); sampled.After(now) {
			now = sampled
		}
	}
	second := previous.matches(p, e, index, now)
	if !second && (!e.Media || e.Copied != "" || e.hasFile() && !e.Retried) {
		return r, false
	}
	wait := 0
	if !second {
		wait = mediaCopyWaitMS
		if b.intake != nil {
			if sampled := b.intake.WaitForFile(wait); sampled.After(now) {
				now = sampled
			}
		}
		if !e.Retried && e.RetryCopy == nil {
			b.mediaRetry = &mediaCopyRetry{peer: p, id: e.ID, index: index,
				ocr: sha256.Sum256([]byte(e.OCR)), since: now, arrived: captionAt}
			r.Action, r.Reason = "retry", "media-copy"
			r.Inbound = &Receipt{Copies: 1, CopyWaitMS: wait}
			return r, true
		}
	}
	// A second observation can be supplied together with the first miss
	// (Retried) or as the next matching event. The copied type wins over
	// the visual media guess. Never send image OCR on a missing copy.
	if e.Copied == "" && e.RetryCopy != nil {
		e.Copied, e.RetryCopy = *e.RetryCopy, nil
	}
	if e.hasFile() {
		r = b.receiveFile(now, p, r, e)
	} else if e.Copied != "" && !b.legacyCopyEvidence {
		// A delayed text copy may itself be the first caption of an
		// earlier attachment. Only inherit its original arrival time for
		// the ordinary caption window, never for commands or confirmations.
		if second && !b.legacyMediaArrival && (b.intake == nil || b.intake.Configured()) &&
			previous.arrived.Before(captionAt) && now.Sub(previous.arrived) < time.Minute {
			captionAt = previous.arrived
		}
		r = b.processText(now, captionAt, p, e, r)
	} else {
		r.Reason = "not-fetched"
		r = r.reply(p.name, "这个图片或文件没取到，没有转过去，请重发")
	}
	if r.Inbound == nil {
		r.Inbound = new(Receipt)
	}
	r.Inbound.Copies, r.Inbound.CopyWaitMS = 2, wait
	return r, true
}

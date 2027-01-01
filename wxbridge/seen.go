package wxbridge

import (
	"strings"
	"time"
)

type bubble struct{ side, text string }

// SetLegacyScreenClock preserves the arrival-based confirmation and group
// limit decisions in v40 and earlier records. Stored times do not change.
func (b *Bridge) SetLegacyScreenClock(legacy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.legacyScreenClock = legacy
}

// Direct events already supply their decision time. On a stable screen,
// include any earlier download or copy time without introducing a delay.
func (b *Bridge) screenTime(at, readAt time.Time) time.Time {
	if readAt.IsZero() {
		return at
	}
	if readAt.After(at) {
		at = readAt
	}
	if b.intake != nil {
		if sampled := b.intake.WaitForFile(0); sampled.After(at) {
			return sampled
		}
	}
	return at
}

// A screen is compared at many possible offsets. Compute each comparison
// key only once per alignment. Retained history still holds the raw text,
// so switching from a replay to new events cannot reuse a stale key.
func (m comparisonMode) historyMatch() func(a, b bubble) bool {
	keys := make(map[string]string)
	key := func(s string) string {
		v, ok := keys[s]
		if !ok {
			v = m.text(s)
			keys[s] = v
		}
		return v
	}
	return func(a, b bubble) bool {
		return a.side == b.side && (a.text == b.text || closeEnough(key(a.text), key(b.text), 90, false))
	}
}

// align places the previous tail over the current screen. A partially
// visible first line only contributes if it matches. Ties favor the most
// recent occurrence to avoid replaying stationary, repeated messages.
func align(previous, current []bubble, same func(a, b bubble) bool) (string, int) {
	if previous == nil {
		return "first", len(current)
	}
	if len(previous) == 0 {
		return "empty", 0
	}
	hitsBest, cut := 0, -1
	for end := range current {
		hits, total := 0, 0
		for j := 0; j <= end && j < len(previous); j++ {
			if same(previous[len(previous)-1-j], current[end-j]) {
				hits++
				total++
			} else if end != j {
				total++
			}
		}
		if hits > 0 && hits >= hitsBest && 5*hits >= 3*total {
			hitsBest, cut = hits, end+1
		}
	}
	if cut < 0 {
		return "lost", len(current)
	}
	return "overlap", cut
}

// Observe accepts a synthetic screen in chronological order. The first
// screen seeds history. Call Handle instead for a single already-new event.
func (b *Bridge) Observe(now time.Time, title string, events []Event) (string, []Result) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.observe(now, title, events, b.ocrCandidate(title), false, nil)
}

// ObserveSelected uses a single exact chat identity for an entire screen.
// It shares the same baseline and duplicate policy as Observe.
func (b *Bridge) ObserveSelected(now time.Time, title string, events []Event, group bool) (string, []Result) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.selected(title)
	if p == nil || p.group() != group {
		b.mediaRetry = nil
		return "unknown-peer", nil
	}
	return b.observe(now, title, events, p, true, nil)
}

type screenGuard struct {
	legacyLostPrefix bool
	freshMention     bool
	filteredGroup    bool
	at               time.Time
	before           func(int) error
	stop             int
	stopped          bool
	err              error
}

// ObserveGuarded runs before under the bridge lock for each fresh incoming
// bubble. The callback must not call the bridge. A non-negative stop commits
// the screen through that bubble but processes only earlier entries.
// On a callback error ordinary overlap stops before that bubble. A lost
// screen is already fully committed before group recovery starts.
func (b *Bridge) ObserveGuarded(now time.Time, title string, events []Event, group bool, before func(int) error, stop int) (string, []Result, bool, error) {
	how, items, stopped, _, err := b.ObserveGuardedAt(now, time.Time{}, title, events, group, before, stop)
	return how, items, stopped, err
}

// ObserveGuardedAt uses the first change for message arrival. The owner
// timestamps the durable prewrite and queue handoff at the stable read.
// On a lost group alignment the second bool reports an unseen @ bubble.
func (b *Bridge) ObserveGuardedAt(now, at time.Time, title string, events []Event, group bool, before func(int) error, stop int) (string, []Result, bool, bool, error) {
	frame, err := b.ObserveGuardedFrame(now, at, title, events, group, before, stop, false)
	return frame.Alignment, frame.Items, frame.Stopped, frame.FreshMention, err
}

// ObserveGuardedAtLegacy preserves the partial lost-screen baseline of
// older interrupted-input records. New observations use ObserveGuardedAt.
func (b *Bridge) ObserveGuardedAtLegacy(now, at time.Time, title string, events []Event, group bool, before func(int) error, stop int) (string, []Result, bool, bool, error) {
	frame, err := b.ObserveGuardedFrame(now, at, title, events, group, before, stop, true)
	return frame.Alignment, frame.Items, frame.Stopped, frame.FreshMention, err
}

// FrameObservation separates the incoming activity clock from routing.
// FilteredGroup reports a fresh left-side bubble committed without a
// result. It discloses neither the unlisted sender nor the bubble content.
type FrameObservation struct {
	Alignment                            string
	Items                                []Result
	Stopped, FreshMention, FilteredGroup bool
}

// ObserveGuardedFrame has the same locking and prewrite rules as
// ObserveGuardedAt. Only old interrupted histories use legacyLostPrefix.
func (b *Bridge) ObserveGuardedFrame(now, at time.Time, title string, events []Event, group bool, before func(int) error, stop int, legacyLostPrefix bool) (FrameObservation, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.selected(title)
	if p == nil || p.group() != group {
		b.mediaRetry = nil
		return FrameObservation{Alignment: "unknown-peer"}, nil
	}
	g := &screenGuard{at: at, before: before, stop: stop, legacyLostPrefix: legacyLostPrefix}
	how, results := b.observe(now, title, events, p, true, g)
	return FrameObservation{Alignment: how, Items: results, Stopped: g.stopped, FreshMention: g.freshMention, FilteredGroup: g.filteredGroup}, g.err
}

func (b *Bridge) observe(now time.Time, title string, events []Event, p *route, strict bool, guard *screenGuard) (string, []Result) {
	b.selectMediaPeer(p)
	if p == nil {
		return "unknown-peer", nil
	}
	current := make([]bubble, len(events))
	for i, e := range events {
		text := e.OCR
		if e.Text != "" {
			text = e.Text
		}
		if len(text) > 128<<10 || (e.Side != "L" && e.Side != "R") {
			return "invalid", nil
		}
		current[i] = bubble{e.Side, text}
	}
	previous := p.screen
	same := b.comparison.historyMatch()
	how, cut := align(previous, current, same)
	// The limit applies to the committed history, not the visible screen.
	// An earlier line may be the only anchor for a long burst of messages.
	if how == "first" || how == "lost" {
		b.mediaRetry = nil
		// Lost group messages are recovered only after committing the
		// whole frame. A restart must not replay its unhandled tail.
		n := len(current)
		if how == "lost" && guard != nil && guard.legacyLostPrefix && guard.stop >= 0 && guard.stop < n {
			n = guard.stop + 1
		}
		p.screen = seenPrefix(nil, current, n)
	}
	advance := func(i int) {
		if i >= cut {
			p.screen = seenPrefix(previous, current[cut:], i+1-cut)
		}
	}
	var out []Result
	var captions []time.Time
	// Dispatch happens after this frame's lock is released. Reserve targets
	// mentioned earlier in the same frame until the owner admits those jobs.
	var reserved []string
	defer func() {
		for _, thread := range reserved {
			delete(b.busy, thread)
		}
	}()
	reserve := func(v Result) {
		if guard != nil && !b.legacyModel && v.Action == "forward" && !b.busy[v.Thread] {
			b.busy[v.Thread] = true
			reserved = append(reserved, v.Thread)
		}
	}
	for i, e := range events {
		if e.Side != "L" {
			advance(i)
			continue
		}
		if how == "lost" {
			known := false
			for _, old := range previous {
				if same(old, current[i]) {
					known = true
					break
				}
			}
			if known {
				continue
			}
			if guard != nil && p.group() && strings.ContainsAny(current[i].text, "@＠") {
				guard.freshMention = true
			}
			if !p.group() {
				if i > 0 && b.mode == "auto" {
					r := b.result(p, "", "reply").reply(p.name, "画面对不上，可能漏了消息；没收到「已送达」的请重发")
					r.Reason = "lost-alignment"
					out = append(out, r)
					break
				}
				continue
			}
		} else if i < cut {
			continue
		}
		if !strict {
			e.Sender = p.ocrSender(e.Sender)
		}
		if strict && p.group() {
			member := p.members[fold(e.Sender)]
			report := b.connectionBlocked && !b.legacyConnection
			if member != e.Sender || report && e.Sender == "" {
				advance(i)
				if report {
					// A failed identity check is observable while disconnected.
					// Commit the bubble without copying, marking or routing it.
					reason := "not-member"
					if e.Sender == "" {
						reason = "no-sender"
					}
					drop := b.result(p, "", "drop").drop(reason)
					drop.BubbleIndex = i
					out = append(out, drop)
				} else if guard != nil {
					guard.filteredGroup = true
				}
				continue
			}
		}
		if guard != nil {
			if i == guard.stop {
				advance(i)
				guard.stopped = true
				break
			}
			if guard.before != nil {
				if guard.err = guard.before(i); guard.err != nil {
					break
				}
			}
		}
		e.Title = title
		if !b.legacyScreenClock {
			e.readAt = now
		}
		arrived := now
		if guard != nil && !guard.at.IsZero() && guard.at.Before(now) {
			arrived = guard.at
		}
		captionAt := arrived
		if i < len(captions) && !captions[i].IsZero() && captions[i].Before(arrived) {
			captionAt = captions[i]
		}
		retry := b.mediaRetry
		item := b.handle(arrived, captionAt, p, e, i)
		if !b.legacyMediaArrival && retry != nil && item.Inbound != nil &&
			item.Inbound.Copies == 2 && item.Inbound.CopyWaitMS == 0 &&
			(b.intake == nil || b.intake.Configured()) {
			captions = retry.arrivals(current, events, now)
		}
		if item.Action == "retry" && !b.legacyMessages {
			if how != "lost" {
				if b.mediaRetry != nil && item.Reason == "media-copy" {
					b.mediaRetry.remember(current, events, arrived, captions)
				}
				// Keep this bubble and everything after it uncommitted.
				// A second frame can supply the retried copy in order.
				if guard != nil {
					item.BubbleIndex = i
				}
				out = append(out, item)
				break
			}
			// A lost group frame is already committed. With no second
			// copy available, request confirmation instead of losing it.
			e.Copied, e.Retried = "", true
			item = b.handle(arrived, arrived, p, e, i)
		}
		advance(i)
		for _, v := range item.Before {
			reserve(v)
		}
		reserve(item)
		if guard != nil && !guard.at.IsZero() && item.Action == "forward" && item.SeenAt.IsZero() {
			item.SeenAt = arrived
		}
		if guard != nil {
			item.BubbleIndex = i
		}
		out = append(out, item)
	}
	return how, out
}

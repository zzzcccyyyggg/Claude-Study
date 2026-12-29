package orca

import (
	"slices"
	"sync"
	"time"
)

const (
	activityKeep  = 50
	activityLead  = 5
	activityGrace = 60
)

// ActivityLedger tracks one allocation's dispatch intervals by conversation.
// The zero value is ready for use. Use the same stable peer and thread keys
// as the dispatch queue. Groups have their own histories but must not be
// included in the private contact list supplied to Owners.
type ActivityLedger struct {
	mu    sync.RWMutex
	peers map[string][]activityTurn
}

type activityTurn struct {
	thread     string
	start, end float64
	closed     bool
}

// Use wall-clock seconds, including the original float rounding at modern
// epoch values. File observations follow the same mtime_ns / 1e9 conversion.
func activitySeconds(t time.Time) float64 {
	ns := t.UnixNano()
	if time.Unix(0, ns).Unix() != t.Unix() {
		return float64(t.Unix()) + float64(t.Nanosecond())/1e9
	}
	return float64(ns) / 1e9
}

func closeActivity(turns []activityTurn, thread string, at float64) {
	for i := range turns {
		if turns[i].thread == thread && !turns[i].closed {
			turns[i].end, turns[i].closed = at, true
		}
	}
}

// Start records successful delivery. A new delivery to the same thread
// ends its preceding open interval without disturbing sibling threads.
func (l *ActivityLedger) Start(peer, thread string, now time.Time) {
	if !label(peer) || !label(thread) {
		return
	}
	at := activitySeconds(now)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.peers == nil {
		l.peers = make(map[string][]activityTurn)
	}
	turns := l.peers[peer]
	closeActivity(turns, thread, at)
	if len(turns) == activityKeep {
		turns = slices.Delete(turns, 0, 1)
	}
	l.peers[peer] = append(turns, activityTurn{thread: thread, start: at})
}

// End records a final reply or terminal failure. Connectivity retries keep
// the interval open. A second End never moves a completed interval's end.
func (l *ActivityLedger) End(peer, thread string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	closeActivity(l.peers[peer], thread, activitySeconds(now))
}

// Restart reconciles a peer's replayed history with its configured threads.
// Only threads with a sent request still awaiting collection may stay open.
// No interval is synthesized from the pending queue.
func (l *ActivityLedger) Restart(peer string, targets, waiting []string, now time.Time) {
	at := activitySeconds(now)
	l.mu.Lock()
	defer l.mu.Unlock()
	turns := slices.DeleteFunc(l.peers[peer], func(t activityTurn) bool {
		return !slices.Contains(targets, t.thread)
	})
	for i := range turns {
		if !turns[i].closed && !slices.Contains(waiting, turns[i].thread) {
			turns[i].end, turns[i].closed = at, true
		}
	}
	l.replace(peer, turns)
}

func (l *ActivityLedger) replace(peer string, turns []activityTurn) {
	if len(turns) == 0 {
		delete(l.peers, peer)
	} else {
		l.peers[peer] = turns
	}
}

// RevokeTarget drops both open and completed intervals for one thread.
func (l *ActivityLedger) RevokeTarget(peer, thread string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.replace(peer, slices.DeleteFunc(l.peers[peer], func(t activityTurn) bool {
		return t.thread == thread
	}))
}

// Revoke drops all history for a removed conversation.
func (l *ActivityLedger) Revoke(peer string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.peers, peer)
}

func (l *ActivityLedger) activeAt(peer string, when, now float64) bool {
	for _, t := range l.peers[peer] {
		end := now
		if t.closed {
			end = t.end
		}
		if t.start-activityLead <= when && when <= end+activityGrace {
			return true
		}
	}
	return false
}

// ActiveAt matches either end of an inclusive activity window.
func (l *ActivityLedger) ActiveAt(peer string, modifiedNS int64, now time.Time) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.activeAt(peer, float64(modifiedNS)/1e9, activitySeconds(now))
}

// Owners considers only the caller's current private contacts in input order.
// A sole contact is the default even without recent activity. For multiple
// contacts, zero or multiple matches do not authorize automatic delivery.
func (l *ActivityLedger) Owners(peers []string, modifiedNS int64, now time.Time) []string {
	if len(peers) == 1 {
		return slices.Clone(peers)
	}
	when, at := float64(modifiedNS)/1e9, activitySeconds(now)
	l.mu.RLock()
	defer l.mu.RUnlock()
	owners := make([]string, 0, len(peers))
	for _, peer := range peers {
		if l.activeAt(peer, when, at) {
			owners = append(owners, peer)
		}
	}
	return owners
}

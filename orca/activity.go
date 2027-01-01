package orca

import (
	"slices"
	"strconv"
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
	legacyClock bool
	mu          sync.RWMutex
	peers       map[string][]activityTurn
}

type activityTurn struct {
	thread     string
	start, end float64
	closed     bool
}

// LegacyActivityLedger is only used to replay histories written before
// queue and turn timestamps shared a clock. Never switch a live ledger.
func LegacyActivityLedger() ActivityLedger { return ActivityLedger{legacyClock: true} }

// The dispatcher records the same instant in sentAt and turns.json.
// Round decimal seconds once, as a JSON reader would. Converting the
// entire nanosecond count to float first can move a boundary by one ULP.
// Only file mtimes and legacy replay use that two-step conversion.
func (l *ActivityLedger) seconds(t time.Time) float64 {
	if l.legacyClock {
		if ns := t.UnixNano(); time.Unix(0, ns).Unix() == t.Unix() {
			return float64(ns) / 1e9
		}
	}
	sec, ns := t.Unix(), t.Nanosecond()
	if sec < 0 || ns == 0 {
		return float64(sec) + float64(ns)/1e9
	}
	fraction := strconv.Itoa(1_000_000_000 + ns)[1:]
	v, _ := strconv.ParseFloat(strconv.FormatInt(sec, 10)+"."+fraction, 64)
	return v
}

// A plain directory can contain the previous projection of exactly
// this instant. Keep the saved value when closing or reopening a turn
// at that tick. Never accept a generic tolerance for future turns.
func (l *ActivityLedger) turnTime(turns []activityTurn, now time.Time) float64 {
	at := l.seconds(now)
	if l.legacyClock {
		return at
	}
	old := LegacyActivityLedger()
	prev := old.seconds(now)
	if prev <= at {
		return at
	}
	useOld := false
	for _, t := range turns {
		if t.start > at && t.start != prev || t.closed && t.end > at && t.end != prev {
			return at
		}
		useOld = useOld || t.start == prev || t.closed && t.end == prev
	}
	if useOld {
		return prev
	}
	return at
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
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.peers == nil {
		l.peers = make(map[string][]activityTurn)
	}
	turns := l.peers[peer]
	at := l.turnTime(turns, now)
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
	closeActivity(l.peers[peer], thread, l.turnTime(l.peers[peer], now))
}

// LastTurnClosed reports whether the latest interval for this conversation
// and thread began at sentAt and has ended. A closed interval does not imply
// a successful collection or a delivered reply.
func (l *ActivityLedger) LastTurnClosed(peer, thread string, sentAt time.Time) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	turns := l.peers[peer]
	for i := len(turns) - 1; i >= 0; i-- {
		if t := turns[i]; t.thread == thread {
			return t.closed && t.start == l.seconds(sentAt)
		}
	}
	return false
}

// Restart reconciles a peer's replayed history with its configured threads.
// Only threads with a sent request still awaiting collection may stay open.
// No interval is synthesized from the pending queue.
func (l *ActivityLedger) Restart(peer string, targets, waiting []string, now time.Time) {
	l.mu.Lock()
	at := l.turnTime(l.peers[peer], now)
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
	return l.activeAt(peer, float64(modifiedNS)/1e9, l.seconds(now))
}

// Owners considers only the caller's current private contacts in input order.
// A sole contact is the default even without recent activity. For multiple
// contacts, zero or multiple matches do not authorize automatic delivery.
func (l *ActivityLedger) Owners(peers []string, modifiedNS int64, now time.Time) []string {
	if len(peers) == 1 {
		return slices.Clone(peers)
	}
	when, at := float64(modifiedNS)/1e9, l.seconds(now)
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

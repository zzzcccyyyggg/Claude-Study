package orca

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const turnTimeLimit = 253402300800 // first second of year 10000 UTC

// The native file belongs to a single peer directory. Only public target
// labels are persisted. The caller supplies this peer's current bindings.
type nativeActivity struct {
	Target string   `json:"target"`
	Start  float64  `json:"start"`
	End    *float64 `json:"end"`
}

func turnBindings(peer string, targets map[string]string) (map[string]string, error) {
	if !label(peer) {
		return nil, ErrInvalid
	}
	byThread := make(map[string]string, len(targets))
	for target, thread := range targets {
		if !label(target) || strings.ContainsRune(target, utf8.RuneError) || !label(thread) || byThread[thread] != "" {
			return nil, ErrInvalid
		}
		byThread[thread] = target
	}
	return byThread, nil
}

// Different threads may overlap. A second turn on the same thread can
// begin exactly when the previous one ends, even at the same clock tick.
func validTurns(turns []activityTurn, now float64) bool {
	last := make(map[string]activityTurn)
	for _, t := range turns {
		if !(t.start >= 0 && t.start <= now && t.start < turnTimeLimit) ||
			t.closed && !(t.end >= t.start && t.end <= now && t.end < turnTimeLimit) {
			return false
		}
		if prev, exists := last[t.thread]; exists && (!prev.closed || t.start < prev.end) {
			return false
		}
		last[t.thread] = t
	}
	return true
}

// ExportTurns returns turns.json in insertion order. An empty history
// encodes as []. Unmapped threads are never silently reassigned or lost.
func (l *ActivityLedger) ExportTurns(peer string, targets map[string]string) ([]byte, error) {
	byThread, err := turnBindings(peer, targets)
	if err != nil {
		return nil, err
	}
	l.mu.RLock()
	turns := slices.Clone(l.peers[peer])
	l.mu.RUnlock()
	if !validTurns(turns, turnTimeLimit) {
		return nil, ErrInvalid
	}
	rows := make([]nativeActivity, len(turns))
	for i, t := range turns {
		target, ok := byThread[t.thread]
		if !ok {
			return nil, ErrInvalid
		}
		rows[i] = nativeActivity{Target: target, Start: t.start}
		if t.closed {
			rows[i].End = &turns[i].end
		}
	}
	return json.Marshal(rows)
}

func turnSeconds(value any) (float64, bool) {
	n, ok := value.(json.Number)
	if !ok || len(n) == 0 || len(n) > 48 || n[0] == '-' {
		return 0, false
	}
	seconds, err := n.Float64()
	return seconds, err == nil
}

// Read exact field names and reject duplicate keys rather than accepting
// encoding/json's case-insensitive matching and last-value-wins semantics.
func readTurn(d *json.Decoder, targets map[string]string) (activityTurn, error) {
	var t activityTurn
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return t, ErrInvalid
	}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		field, ok := key.(string)
		if err != nil || !ok || seen[field] {
			return t, ErrInvalid
		}
		seen[field] = true
		value, err := d.Token()
		if err != nil {
			return t, ErrInvalid
		}
		switch field {
		case "target":
			name, ok := value.(string)
			if !ok || targets[name] == "" {
				return t, ErrInvalid
			}
			t.thread = targets[name]
		case "start":
			if t.start, ok = turnSeconds(value); !ok {
				return t, ErrInvalid
			}
		case "end":
			if value != nil {
				if t.end, ok = turnSeconds(value); !ok {
					return t, ErrInvalid
				}
				t.closed = true
			}
		default:
			return t, ErrInvalid
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || !seen["target"] || !seen["start"] {
		return t, ErrInvalid
	}
	return t, nil
}

// ImportTurns replaces only this peer's history after the entire file
// validates. waiting contains bound thread keys whose queues still have
// a sent request. An omitted or null end closes at restart unless waiting.
// A sent queue does not manufacture a missing interval.
func (l *ActivityLedger) ImportTurns(peer string, raw []byte, targets map[string]string, waiting []string, now time.Time) error {
	byThread, err := turnBindings(peer, targets)
	at := l.seconds(now)
	if err != nil || len(raw) > 128<<10 || !utf8.Valid(raw) || at < 0 || at >= turnTimeLimit {
		return ErrInvalid
	}
	keep := make(map[string]bool, len(waiting))
	for _, thread := range waiting {
		if byThread[thread] == "" || keep[thread] {
			return ErrInvalid
		}
		keep[thread] = true
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return ErrInvalid
	}
	var turns []activityTurn
	for d.More() {
		if len(turns) == activityKeep {
			return ErrInvalid
		}
		t, err := readTurn(d, targets)
		if err != nil {
			return err
		}
		turns = append(turns, t)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim(']') {
		return ErrInvalid
	}
	if _, err := d.Token(); err != io.EOF {
		return ErrInvalid
	}
	at = l.turnTime(turns, now)
	if !validTurns(turns, at) {
		return ErrInvalid
	}
	for i, t := range turns {
		if !t.closed && !keep[t.thread] {
			turns[i].closed, turns[i].end = true, at
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(turns) > 0 && l.peers == nil {
		l.peers = make(map[string][]activityTurn)
	}
	l.replace(peer, turns)
	return nil
}

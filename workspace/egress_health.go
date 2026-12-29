package workspace

import (
	"regexp"
	"strconv"
	"strings"
)

// EgressHealth represents a bounded, caller-supplied observation. No probe
// is performed. Missing latency and failed historical samples stay distinct.
type EgressHealth struct {
	OK      bool    `json:"ok"`
	MS      *int    `json:"ms"`
	At      int64   `json:"at"`
	N       int     `json:"n"`
	Fails   int     `json:"fails"`
	Kind    *string `json:"kind"`
	History []*int  `json:"history"`
}

var healthLine = regexp.MustCompile(`^egress ok=([01]) ms=([0-9]{1,7}) at=([0-9]{1,12}) n=([0-9]{1,9}) fails=([0-9]{1,6}) kind=(connect|handshake|auth|refused|dns|timeout|-) h=((?:[0-9]{1,7}|x)(?:,(?:[0-9]{1,7}|x)){0,9}|-)$`)
var restartCount = regexp.MustCompile(`^[0-9]{1,9}$`)

func ParseEgressHealth(text string) *EgressHealth {
	if len(text) > 256 {
		return nil
	}
	m := healthLine.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	h := &EgressHealth{OK: m[1] == "1", History: []*int{}}
	if ms, _ := strconv.Atoi(m[2]); ms > 0 {
		h.MS = &ms
	}
	h.At, _ = strconv.ParseInt(m[3], 10, 64)
	h.N, _ = strconv.Atoi(m[4])
	h.Fails, _ = strconv.Atoi(m[5])
	if m[6] != "-" {
		kind := m[6]
		h.Kind = &kind
	}
	if m[7] != "-" {
		for _, v := range strings.Split(m[7], ",") {
			var sample *int
			if v != "x" {
				n, _ := strconv.Atoi(v)
				sample = &n
			}
			h.History = append(h.History, sample)
		}
	}
	return h
}

type EgressUnit struct {
	Active string `json:"active"`
	Sub    string `json:"sub"`
}

type EgressTest struct {
	ID        string        `json:"id"`
	Forwarder bool          `json:"forwarder"`
	Health    *EgressHealth `json:"health"`
	TimedOut  bool          `json:"timedOut"`
}

type egressObservation struct {
	unit                 EgressUnit
	listening            bool
	statusText, restarts string
	guard                *bool
}

func (o egressObservation) running() bool {
	return o.unit.Active == "active" && o.unit.Sub == "running"
}

// Synthetic samples are bounded to t=0 through t=25. Malformed health
// observations become missing values and no caller text is ever echoed.
func parseEgressObservation(raw []byte, base egressObservation, test bool) (egressObservation, []string, error) {
	if len(raw) == 0 {
		return base, nil, nil
	}
	if len(raw) > 12288 {
		return base, nil, ErrInvalid
	}
	var frames []string
	o := base
	var guard bool
	fields := map[string]any{"active": &o.unit.Active, "sub": &o.unit.Sub, "listening": &o.listening,
		"statusText": &o.statusText, "restarts": &o.restarts, "guard": &guard}
	if test {
		fields["frames"] = &frames
	}
	keys, e := requestFields(raw, fields)
	if e != nil || len(frames) > 26 {
		return base, nil, ErrInvalid
	}
	if keys["guard"] {
		o.guard = &guard
	}
	switch o.unit.Active {
	case "", "unknown", "active", "inactive", "activating", "deactivating", "failed", "reloading":
	default:
		return base, nil, ErrInvalid
	}
	switch o.unit.Sub {
	case "", "unknown", "running", "dead", "failed", "exited", "auto-restart", "start", "stop", "start-pre", "stop-sigterm":
	default:
		return base, nil, ErrInvalid
	}
	if !restartCount.MatchString(o.restarts) {
		o.restarts = ""
	}
	if ParseEgressHealth(o.statusText) == nil {
		o.statusText = ""
	}
	return o, frames, nil
}

func egressCurrent(h *EgressHealth, changed, now int64) bool {
	return h != nil && h.At >= changed && (h.At <= now || h.At-now <= 5)
}

func egressTest(id string, o egressObservation, frames []string, changed, now int64) EgressTest {
	out := EgressTest{ID: id, Forwarder: o.running()}
	if !out.Forwarder {
		return out
	}
	before := ParseEgressHealth(o.statusText)
	seen := -1
	if before != nil {
		seen = before.N
	}
	if egressCurrent(before, changed, now) {
		out.Health = before
	}
	for _, text := range frames {
		if h := ParseEgressHealth(text); h != nil {
			out.Health = h
			if h.N > seen {
				return out
			}
		}
	}
	out.TimedOut = true
	return out
}

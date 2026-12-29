package wxbridge

import (
	"errors"
	"regexp"
	"sync"
	"time"
)

const (
	YieldCode         = 5
	yieldWait         = 15 * time.Second
	yieldGrace        = 5 * time.Second
	yieldStaleSeconds = 90
)

// YieldEvent describes a simulated bridge. Running and UpdatedAt are observations,
// not requests to inspect an OS process. UpdatedAt is a Unix second.
type YieldEvent struct {
	Op        string `json:"op"`
	Owner     string `json:"owner,omitempty"`
	Running   bool   `json:"running,omitempty"`
	State     string `json:"state,omitempty"`
	UpdatedAt *int64 `json:"updated_at,omitempty"`
}

type YieldState struct {
	Phase   string `json:"phase"`
	Blocked bool   `json:"blocked"`
	Code    int    `json:"code"`
	Owner   string `json:"owner,omitempty"`
	Busy    bool   `json:"busy"`
}

type YieldLock struct {
	mu    sync.Mutex
	state YieldState
	since time.Time
}

var (
	yieldOwner    = regexp.MustCompile("^[a-zA-Z0-9_-]{1,48}$")
	errYieldOwner = errors.New("diagnostic lock ownership conflict")
)

func (l *YieldLock) Blocked() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state.Blocked
}

// Step is driven by a session clock. No timers or process controls are created.
func (l *YieldLock) Step(now time.Time, q YieldEvent) (YieldState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state.Phase == "" {
		l.state.Phase = "idle"
	}
	if q.Op == "status" {
		return l.state, nil
	}
	if !yieldOwner.MatchString(q.Owner) {
		return l.state, errSample
	}
	switch q.Op {
	case "hold":
		if l.state.Blocked {
			return l.state, errYieldOwner
		}
		l.since = now
		recent := q.UpdatedAt != nil && *q.UpdatedAt >= now.Unix()-yieldStaleSeconds && q.State != "diag"
		l.state = YieldState{Owner: q.Owner, Blocked: true, Busy: q.Running || recent}
	case "poll", "release", "abandon":
		if q.Owner != l.state.Owner {
			return l.state, errYieldOwner
		}
		if q.Op != "poll" {
			l.state = YieldState{Phase: "idle"}
			return l.state, nil
		}
		if now.Before(l.since) {
			return l.state, errSample
		}
		if l.state.Phase == "diag" {
			return l.state, nil
		}
	default:
		return l.state, errSample
	}
	elapsed := now.Sub(l.since)
	switch {
	case !q.Running:
		l.state.Phase = "diag"
		l.state.Code = YieldCode
	case elapsed >= yieldWait+2*yieldGrace:
		// Modeled failure releases the reservation as the diagnostic unwinds.
		l.state = YieldState{Phase: "timeout"}
	case elapsed >= yieldWait+yieldGrace:
		l.state.Phase = "final-wait"
	case elapsed >= yieldWait:
		l.state.Phase = "stalled"
	default:
		l.state.Phase = "waiting"
	}
	return l.state, nil
}

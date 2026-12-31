package wxbridge

import (
	"errors"
	"sync"
	"time"
)

// DesktopLease is the process-ownership boundary used by a desktop watcher.
// It records a logical owner, a process identifier and a monotonically
// increasing launch generation. The lease does not inspect or start an OS
// process. A platform adapter owns that work and reports a verified PID and
// exit event here.
//
// Keeping this state separate from Watch makes an adapter able to reject a
// second process before it starts and to ignore a delayed exit notification
// from an older process after a restart.
type DesktopLease struct {
	mu         sync.Mutex
	owner      string
	generation uint64
	pid        int64
	started    time.Time
	running    bool
	last       DesktopLeaseExit
}

type DesktopLeaseState struct {
	Owner      string            `json:"owner,omitempty"`
	Generation uint64            `json:"generation"`
	PID        int64             `json:"pid,omitempty"`
	StartedAt  time.Time         `json:"started_at,omitempty"`
	Running    bool              `json:"running"`
	LastExit   *DesktopLeaseExit `json:"last_exit,omitempty"`
}

type DesktopLeaseExit struct {
	Generation uint64    `json:"generation"`
	Code       int       `json:"exit_code"`
	At         time.Time `json:"at"`
}

var (
	ErrDesktopLeaseBusy  = errors.New("desktop process already owned")
	ErrDesktopLeaseOwner = errors.New("desktop process owner mismatch")
	ErrDesktopLeaseInput = errors.New("invalid desktop process lease")
)

func (l *DesktopLease) snapshotLocked() DesktopLeaseState {
	state := DesktopLeaseState{
		Owner:      l.owner,
		Generation: l.generation,
		PID:        l.pid,
		StartedAt:  l.started,
		Running:    l.running,
	}
	if l.last.Generation != 0 {
		last := l.last
		state.LastExit = &last
	}
	return state
}

// Start acquires the lease for one process launch. An active lease belongs to
// its current owner until Exit is accepted.
func (l *DesktopLease) Start(owner string, pid int64, now time.Time) (DesktopLeaseState, error) {
	if !yieldOwner.MatchString(owner) || pid <= 0 || now.IsZero() {
		return DesktopLeaseState{}, ErrDesktopLeaseInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running {
		return l.snapshotLocked(), ErrDesktopLeaseBusy
	}
	l.generation++
	if l.generation == 0 {
		return DesktopLeaseState{}, ErrDesktopLeaseInput
	}
	l.owner, l.pid, l.started, l.running = owner, pid, now, true
	return l.snapshotLocked(), nil
}

// Exit records a process termination. The bool result is true when the event
// was stale and therefore ignored. A stale event never changes the active
// owner or generation.
func (l *DesktopLease) Exit(owner string, generation uint64, code int, now time.Time) (DesktopLeaseState, bool, error) {
	if !yieldOwner.MatchString(owner) || generation == 0 || now.IsZero() {
		return DesktopLeaseState{}, false, ErrDesktopLeaseInput
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if owner != l.owner {
		return l.snapshotLocked(), false, ErrDesktopLeaseOwner
	}
	if !l.running || generation != l.generation {
		return l.snapshotLocked(), true, nil
	}
	l.running = false
	l.pid = 0
	l.last = DesktopLeaseExit{Generation: generation, Code: code, At: now}
	return l.snapshotLocked(), false, nil
}

func (l *DesktopLease) State() DesktopLeaseState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.snapshotLocked()
}

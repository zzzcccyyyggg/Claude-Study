package wxbridge

import (
	"errors"
	"sync"
	"time"
)

// DesktopSupervisor composes the OS process lock, the logical desktop lease,
// and the generation-aware Watch state. It is an adapter boundary for a real
// desktop integration. It does not start a process, inspect a window, or
// authenticate a client.
//
// AcquireDesktopSupervisor must be called before launching the desktop
// process. After Watch.Poll returns Launch, the platform adapter starts its
// process and calls Attach with the verified PID. ExitFor must receive the
// generation returned by Poll and the same owner used at acquisition.
type DesktopSupervisor struct {
	mu    sync.Mutex
	owner string
	path  string
	lock  *DesktopProcessLock
	watch Watch
	lease DesktopLease
}

var (
	ErrDesktopSupervisorInput    = errors.New("invalid desktop supervisor input")
	ErrDesktopSupervisorClosed   = errors.New("desktop supervisor is closed")
	ErrDesktopSupervisorNotLive  = errors.New("desktop supervisor has no live worker")
	ErrDesktopSupervisorAttached = errors.New("desktop supervisor worker is already attached")
	ErrDesktopSupervisorRunning  = errors.New("desktop supervisor still has a running worker")
)

// AcquireDesktopSupervisor acquires an OS-backed single-instance lock and
// starts the logical watcher. The lock stays held until Close succeeds.
func AcquireDesktopSupervisor(path, owner string, once bool) (*DesktopSupervisor, error) {
	if !yieldOwner.MatchString(owner) {
		return nil, ErrDesktopSupervisorInput
	}
	lock, err := AcquireDesktopProcessLock(path)
	if err != nil {
		return nil, err
	}
	s := &DesktopSupervisor{owner: owner, path: lock.Path(), lock: lock}
	if !s.watch.Start(once) {
		_ = lock.Close()
		return nil, ErrDesktopSupervisorInput
	}
	return s, nil
}

// Path returns the normalized process-lock path.
func (s *DesktopSupervisor) Path() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.path
}

// Owner returns the logical desktop owner bound to this supervisor.
func (s *DesktopSupervisor) Owner() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.owner
}

// Poll delegates one generation-aware watch observation.
func (s *DesktopSupervisor) Poll(now time.Time, off, held bool) (WatchStep, error) {
	if s == nil {
		return WatchStep{}, ErrDesktopSupervisorClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return WatchStep{}, ErrDesktopSupervisorClosed
	}
	return s.watch.Poll(now, off, held), nil
}

// Attach records a platform-verified PID for the currently running watch
// generation. The PID is never invented or inspected by this package.
func (s *DesktopSupervisor) Attach(pid int64, now time.Time) (DesktopLeaseState, error) {
	if s == nil {
		return DesktopLeaseState{}, ErrDesktopSupervisorClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return DesktopLeaseState{}, ErrDesktopSupervisorClosed
	}
	if !s.watch.Running() {
		return DesktopLeaseState{}, ErrDesktopSupervisorNotLive
	}
	if s.lease.State().Running {
		return s.lease.State(), ErrDesktopSupervisorAttached
	}
	return s.lease.Start(s.owner, pid, now)
}

// ExitFor records a verified process exit and advances the watch state. A
// delayed generation is accepted by both guards as an ignored stale event.
func (s *DesktopSupervisor) ExitFor(now time.Time, generation uint64, code int, off bool) (WatchStep, error) {
	if s == nil {
		return WatchStep{}, ErrDesktopSupervisorClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return WatchStep{}, ErrDesktopSupervisorClosed
	}
	lease := s.lease.State()
	if !lease.Running || lease.Generation == 0 {
		return WatchStep{}, ErrDesktopSupervisorNotLive
	}
	if _, _, err := s.lease.Exit(s.owner, generation, code, now); err != nil {
		return WatchStep{}, err
	}
	return s.watch.ExitFor(now, generation, code, off), nil
}

// State returns a consistent snapshot of the lock, lease and watcher.
func (s *DesktopSupervisor) State(now time.Time) (DesktopSupervisorState, error) {
	if s == nil {
		return DesktopSupervisorState{}, ErrDesktopSupervisorClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return DesktopSupervisorState{}, ErrDesktopSupervisorClosed
	}
	return DesktopSupervisorState{
		Owner: s.owner,
		Path:  s.path,
		Watch: s.watch.Status(now),
		Lease: s.lease.State(),
	}, nil
}

// DesktopSupervisorState is a read-only snapshot for status and diagnostics.
type DesktopSupervisorState struct {
	Owner string            `json:"owner"`
	Path  string            `json:"path"`
	Watch WatchStep         `json:"watch"`
	Lease DesktopLeaseState `json:"lease"`
}

// Close stops an idle supervisor and releases its OS lock. A live worker must
// report ExitFor first so another desktop cannot start while the old process
// is still running.
func (s *DesktopSupervisor) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	if s.lease.State().Running || s.watch.Running() {
		return ErrDesktopSupervisorRunning
	}
	s.watch.stop(0)
	err := s.lock.Close()
	s.lock = nil
	return err
}

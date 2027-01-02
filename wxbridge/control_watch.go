package wxbridge

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ControlWatch coordinates offline control files only. It has no client,
// process ID or heartbeat. Keep its lock open across sleeps, but close the
// Store after each call so pause and status can use the same directory.
type ControlWatch struct {
	mu        sync.Mutex
	lock      *os.File
	home      os.FileInfo
	marker    string
	tmp       string
	control   string
	watch     Watch
	timer     Cycle
	idle      bool
	signature [sha256.Size]byte
	last      WatchStep
}

// ControlStep keeps a simulated worker exit separate from the watcher's own
// exit code. A restart is not evidence that any desktop process was started.
type ControlStep struct {
	WatchStep
	WorkerExit int `json:"worker_exit,omitempty"`
}

// StartControlWatch reserves the same watch.lock as the single-step command.
// An empty control argument is for the lock alone. It never selects a default
// directory. The file is a registered private blob, not a PID or a claim of
// liveness. The OS releases ownership on close or process exit.
func (s *Store) StartControlWatch(control string) (*ControlWatch, error) {
	if control != "" && !filepath.IsAbs(control) {
		return nil, ErrStoreUnsafe
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	index, err := s.inspect(false)
	if err != nil {
		return nil, err
	}
	if s.bridgeFiles || index.Files["watch.lock"] == "json" {
		return nil, ErrStoreUnsafe
	}
	home, err := s.root.Stat(".")
	if err != nil {
		return nil, err
	}
	f, err := s.regular("watch.lock", os.O_RDWR)
	if err == nil && index.Files["watch.lock"] != "blob" {
		f.Close()
		return nil, ErrStoreUnsafe
	}
	if errors.Is(err, os.ErrNotExist) {
		if err = s.writeLocked("watch.lock", "blob", nil); err != nil {
			return nil, err
		}
		f, err = s.regular("watch.lock", os.O_RDWR)
	}
	if err != nil {
		return nil, err
	}
	if err = storeLock(f); err != nil {
		f.Close()
		if errors.Is(err, ErrStoreBusy) {
			return nil, ErrDesktopProcessBusy
		}
		return nil, err
	}
	w := &ControlWatch{lock: f, home: home, marker: s.marker, tmp: s.tmp, control: control}
	w.watch.Start(false)
	return w, nil
}

func (w *ControlWatch) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lock == nil {
		return nil
	}
	err := w.lock.Close()
	w.lock = nil
	return err
}

func (w *ControlWatch) owns(s *Store) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == nil || w.marker != s.marker {
		return false
	}
	home, err := s.root.Stat(".")
	if err != nil || !os.SameFile(w.home, home) {
		return false
	}
	held, err := w.lock.Stat()
	if err != nil || !storePrivateFile(w.lock, held) {
		return false
	}
	current, err := s.root.Lstat("watch.lock")
	return err == nil && !storeLink(current) && os.SameFile(held, current)
}

// ReopenStore reacquires the short writer lock between ticks. Do not use
// OpenStore here: a missing or newly empty home must never be initialized.
// Check the original directory and watch lock before recovering any pending
// write. inspect rechecks the existing marker against its original contents.
func (w *ControlWatch) ReopenStore(home string) (*Store, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lock == nil {
		return nil, os.ErrClosed
	}
	if w.control == "" || !filepath.IsAbs(home) {
		return nil, ErrStoreUnsafe
	}
	root, err := walkStoreDir(home, false)
	if err != nil {
		return nil, err
	}
	s := &Store{root: root, marker: w.marker, tmp: w.tmp}
	if !w.owns(s) {
		s.Close()
		return nil, ErrStoreUnsafe
	}
	s.guard, err = s.regular(storeMarker, os.O_RDWR)
	if err == nil {
		err = storeLock(s.guard)
	}
	if err == nil {
		var index storeManifest
		index, err = s.inspect(true)
		if err == nil && index.Files["watch.lock"] != "blob" {
			err = ErrStoreUnsafe
		}
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Poll samples one due control tick. An idle worker waits for any change in
// the roster. An active worker checks it on its normal 30-second deadline.
// A subsequent launch always re-reads the files after the watcher's delay.
func (w *ControlWatch) Poll(s *Store, now time.Time) (ControlStep, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lock == nil {
		return ControlStep{}, os.ErrClosed
	}
	if w.control == "" || !w.owns(s) {
		return ControlStep{}, ErrStoreUnsafe
	}
	if wait := w.watch.Status(now); wait.WaitMS > 0 {
		return ControlStep{WatchStep: wait}, nil
	}
	phase := readLaunch
	// Commit the advanced deadline only when the observation succeeds.
	// A failed mode write or unreadable control file must not skip a retry.
	timer := w.timer
	if w.watch.Running() {
		switch {
		case w.idle:
			phase = readIdle
		case timer.pollConfig(now):
			phase = readRecheck
		default:
			phase = readActive
		}
	}
	roster, err := s.watchControl(w.control, phase)
	if err != nil {
		return ControlStep{}, err
	}
	if roster.missingControl {
		return ControlStep{}, os.ErrNotExist
	}
	w.timer = timer
	worker := w.watch.Poll(now, roster.Off, false)
	step := ControlStep{WatchStep: worker}
	if worker.Run {
		if worker.Launch {
			w.idle, w.signature = roster.NoPeers, roster.signature
			w.timer.Start(now)
		}
		switch {
		case roster.Off:
			step.WorkerExit = 3
		case (phase == readRecheck || phase == readIdle) && roster.signature != w.signature:
			step.WorkerExit = 4
		}
		next := w.watch.CompleteFor(now, worker.Generation, CycleStep{ExitCode: step.WorkerExit}, w.idle, roster.Off)
		if step.WorkerExit != 0 {
			step.WatchStep = next
		} else {
			step.WaitMS = next.WaitMS
			if w.idle {
				step.Phase = "no-peers"
			}
		}
	}
	// Preserve the launch observation on repeated idle polls. Status uses
	// that verified launch to suppress an obsolete running instruction.
	if step.Phase != w.last.Phase || step.Generation != w.last.Generation {
		if err := s.Save("watch.json", step); err != nil {
			return ControlStep{}, err
		}
		w.last = step.WatchStep
	}
	return step, nil
}

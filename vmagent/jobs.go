package vmagent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"
	"wscompute/proto"
	"wscompute/vmproto"
)

// LocalJobs uses real child lifetimes and log files. The replay never passes
// a received argv, environment or working directory to an operating system.
type LocalJobs struct {
	// The in-process guest link has its own lock. Never hold it across a long
	// output read: a replacement connection must be able to interrupt the poll.
	guestMu        sync.Mutex
	guest          *GuestSession
	mu             sync.Mutex
	store          *DiskProjects
	history        *OutputHistory
	jobs           map[string]*localJob
	order          []string
	workers        sync.WaitGroup
	nativeDisabled bool
	toolRunner     ToolchainRunner
	toolMu         sync.Mutex
	closing        bool
	changed        chan struct{}
}
type localJob struct {
	info proto.ActiveJob
	bg   bool
	stop context.CancelFunc
}

func NewLocalJobs(store *DiskProjects, history *OutputHistory) *LocalJobs {
	return NewLocalJobsWithToolchainRunner(store, history, nil)
}

// NewLocalJobsWithToolchainRunner is the explicit guest-runtime constructor.
// Callers that have already entered the disposable guest namespace may inject
// a runner here. The ordinary constructor remains receipt-only and has no
// network or package-manager side effects.
func NewLocalJobsWithToolchainRunner(store *DiskProjects, history *OutputHistory, runner ToolchainRunner) *LocalJobs {
	return &LocalJobs{store: store, history: history, jobs: map[string]*localJob{}, toolRunner: runner, changed: make(chan struct{}, 1)}
}
func (j *LocalJobs) notify() {
	select {
	case j.changed <- struct{}{}:
	default:
	}
}
func (j *LocalJobs) Changes() <-chan struct{} { return j.changed }
func (j *LocalJobs) beginShutdown() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.closing = true
	j.cancelActiveLocked()
}
func (j *LocalJobs) cancelActiveLocked() {
	changed := false
	for _, item := range j.jobs {
		if item.stop != nil && item.info.State != "cancelling" {
			item.info.State = "cancelling"
			item.stop()
			changed = true
		}
	}
	if changed {
		j.notify()
	}
}

// SetToolchainRunner opts in to real guest-side installations. The default nil
// runner deliberately keeps the offline receipt-only behavior.
func (j *LocalJobs) SetToolchainRunner(r ToolchainRunner) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.toolRunner = r
}

// SetNativeAllowed handles one-way policy changes. Jobs stay in the output
// history. Each worker publishes its final state when its child has exited.
func (j *LocalJobs) SetNativeAllowed(allowed bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.nativeDisabled = !allowed
	if !allowed {
		j.cancelActiveLocked()
	}
}
func (j *LocalJobs) Close() {
	j.guestMu.Lock()
	if j.guest != nil {
		j.guest.detachLocked()
	}
	j.guestMu.Unlock()
	j.beginShutdown()
	j.workers.Wait()
}

type jobWriter struct {
	logs *OutputHistory
	id   string
}

func (w jobWriter) Write(p []byte) (int, error) {
	if err := w.logs.Append(w.id, p); err != nil {
		return 0, err
	}
	return len(p), nil
}
func timeoutFor(q vmproto.ExecStart) time.Duration {
	if q.TimeoutSec == 0 && !q.Bg {
		return time.Hour
	}
	return time.Duration(q.TimeoutSec) * time.Second
}
func (j *LocalJobs) execStart(q vmproto.ExecStart) (proto.ActiveJob, error) {
	return j.execStartForSetup(q, vmproto.Setup{})
}

func (j *LocalJobs) execStartForSetup(q vmproto.ExecStart, setup vmproto.Setup) (proto.ActiveJob, error) {
	empty := proto.ActiveJob{}
	if err := q.Validate(); err != nil {
		return empty, &vmproto.Error{Code: "bad_request", Msg: err.Error()}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closing {
		return empty, &vmproto.Error{Code: "offline", Msg: "agent stopping"}
	}
	if j.nativeDisabled {
		return empty, &vmproto.Error{Code: "disabled", Msg: "当前策略不允许虚拟机命令"}
	}
	if _, err := j.history.agent.get(q.ID); err == nil {
		return empty, &vmproto.Error{Code: "exists", Msg: "id already used"}
	}
	running := 0
	for _, item := range j.jobs {
		if item.stop != nil && item.bg == q.Bg {
			running++
		}
	}
	if running >= 4 {
		return empty, &vmproto.Error{Code: "busy", Msg: "too many commands running"}
	}
	executable, err := os.Executable()
	if err != nil {
		return empty, err
	}
	input, err := j.store.workerInput(q, setup)
	if err != nil {
		return empty, err
	}
	defer input.close()
	snap := j.store.snapshotProject(q.Dir)
	if err = j.history.Start(q.ID, 32<<20); err != nil {
		return empty, err
	}
	start := time.Now()
	var ctx context.Context
	var cancel context.CancelFunc
	if duration := timeoutFor(q); duration > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), duration)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	cmd := exec.CommandContext(ctx, executable, "-offline-worker", input.mode)
	// Request assignments can be rendered by a query. Never pass them to
	// the worker process, even when the request names a loader variable.
	worker := q
	worker.Env = nil
	cmd.Env, err = BuildOfflineEnvironment(worker)
	if err != nil {
		cancel()
		j.history.discard(q.ID)
		return empty, &vmproto.Error{Code: "bad_request", Msg: err.Error()}
	}
	cmd.Stdin = input.input
	cmd.Stdout = jobWriter{j.history, q.ID}
	cmd.Stderr = cmd.Stdout
	if err = cmd.Start(); err != nil {
		cancel()
		j.history.discard(q.ID)
		return empty, &vmproto.Error{Code: "start", Msg: err.Error()}
	}
	row := &localJob{info: proto.ActiveJob{ID: q.ID, Task: "虚拟机命令", State: "running"}, bg: q.Bg, stop: cancel}
	j.jobs[q.ID] = row
	j.order = append(j.order, q.ID)
	j.notify()
	j.workers.Add(1)
	go func() {
		defer j.workers.Done()
		err := cmd.Wait()
		cause := ctx.Err()
		code, signal := exitOf(cmd.ProcessState)
		if err == nil && input.suffix != "" {
			err = j.history.Append(q.ID, []byte(input.suffix))
		}
		if err != nil && code == 0 {
			code = -1
		}
		result := vmproto.ExecExit{ID: q.ID, Code: code, Signal: signal, DurationMs: time.Since(start).Milliseconds(), TimedOut: errors.Is(cause, context.DeadlineExceeded), Cancelled: errors.Is(cause, context.Canceled)}
		result.TrackedChanges = j.store.projectChanges(snap)
		j.mu.Lock()
		defer j.mu.Unlock()
		cancel()
		row.stop = nil
		switch {
		case result.Cancelled:
			row.info.State = "cancelled"
		case result.Code != 0 || result.TimedOut:
			row.info.State = "failed"
		default:
			row.info.State = "done"
		}
		_ = j.history.Finish(result)
		j.prune()
		j.notify()
	}()
	return row.info, nil
}
func (j *LocalJobs) prune() {
	keep := j.order[:0]
	for _, id := range j.order {
		if _, err := j.history.agent.get(id); err != nil {
			delete(j.jobs, id)
		} else {
			keep = append(keep, id)
		}
	}
	j.order = keep
}
func (j *LocalJobs) execSignal(q vmproto.ExecSignal) (proto.ActiveJob, error) {
	if err := q.Validate(); err != nil {
		return proto.ActiveJob{}, &vmproto.Error{Code: "bad_request", Msg: err.Error()}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	item := j.jobs[q.ID]
	if item == nil {
		return proto.ActiveJob{}, &vmproto.Error{Code: "not_found", Msg: "no such command"}
	}
	if item.stop != nil {
		item.info.State = "cancelling"
		item.stop()
		j.notify()
	}
	return item.info, nil
}
func (j *LocalJobs) List(active bool) []proto.ActiveJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := []proto.ActiveJob{}
	for i := len(j.order) - 1; i >= 0; i-- {
		item := j.jobs[j.order[i]]
		if !active || item.stop != nil {
			out = append(out, item.info)
		}
	}
	return out
}

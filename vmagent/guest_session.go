package vmagent

import (
	"context"
	"errors"
	"fmt"
	"time"
	_ "time/tzdata"
	"wscompute/proto"
	"wscompute/vmproto"
)

// GuestSession is the already-connected, in-memory station/guest boundary.
// It is not a network endpoint. All effects are limited to the replay root,
// output history and the same fixed test workers as the public adapter.
type GuestSession struct {
	jobs            *LocalJobs
	life            context.Context
	cancel          context.CancelFunc
	configured      bool
	stopping        bool
	setup           vmproto.Setup
	diskGB          int
	toolProxyStatus int
}

// Validate the region before changing either the station or the guest. A
// disposable guest can lack /usr/share/zoneinfo, so include Go's zone data.
func ValidGuestRegion(r proto.WorkspaceRegion) bool {
	if !r.Valid() || r.Timezone == "Local" {
		return false
	}
	_, e := time.LoadLocation(r.Timezone)
	return e == nil
}

// CurrentSetup is a snapshot of the guest's simulated configuration.
func (g *GuestSession) CurrentSetup() (vmproto.Setup, bool) {
	g.jobs.guestMu.Lock()
	defer g.jobs.guestMu.Unlock()
	return g.setup, g.jobs.guest == g && g.configured && !g.stopping
}

// ToolProxyStatus reports the helper result for the current setup only. The
// wire acknowledgement still contains just the region, even on file errors.
func (g *GuestSession) ToolProxyStatus() (int, bool) {
	g.jobs.guestMu.Lock()
	defer g.jobs.guestMu.Unlock()
	if g.jobs.guest != g || !g.configured || g.stopping {
		return 0, false
	}
	return g.toolProxyStatus, true
}

func (j *LocalJobs) AttachGuest() *GuestSession {
	j.guestMu.Lock()
	defer j.guestMu.Unlock()
	if j.guest != nil {
		j.guest.detachLocked()
	}
	ctx, cancel := context.WithCancel(context.Background())
	g := &GuestSession{jobs: j, life: ctx, cancel: cancel}
	j.guest = g
	return g
}
func (g *GuestSession) dropSyncLocked() {
	d := g.jobs.store
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dropProject()
}
func (g *GuestSession) detachLocked() {
	if g.jobs.guest != g {
		return
	}
	g.cancel()
	g.dropSyncLocked()
	g.jobs.guest = nil
}
func (g *GuestSession) Close() {
	g.jobs.guestMu.Lock()
	defer g.jobs.guestMu.Unlock()
	g.detachLocked()
}

var _ vmproto.Handler = (*GuestSession)(nil).Handle

func (g *GuestSession) Handle(ctx context.Context, m vmproto.Msg) (any, error) {
	// Handler callers normally pass a live context, but a nil context should
	// not turn an otherwise valid guest request into a panic at ctx.Err().
	// Normalize it at this public boundary before dispatch builds lifecycle
	// children for reads and toolchain operations.
	if ctx == nil {
		ctx = context.Background()
	}
	value, err := g.dispatch(ctx, m)
	// Agent.handle returns an empty acknowledgement for these requests.
	// Only the public station adapter consumes the synthetic ActiveJob.
	if _, isJob := value.(proto.ActiveJob); isJob {
		return nil, err
	}
	return value, err
}
func (g *GuestSession) dispatch(ctx context.Context, m vmproto.Msg) (any, error) {
	j := g.jobs
	j.guestMu.Lock()
	if j.guest != g {
		j.guestMu.Unlock()
		return nil, &vmproto.Error{Code: "setup_required", Msg: "session replaced"}
	}
	if g.stopping && m.T != "shutdown" {
		j.guestMu.Unlock()
		return nil, &vmproto.Error{Code: "busy", Msg: "shutting down"}
	}
	if err := ctx.Err(); err != nil {
		j.guestMu.Unlock()
		return nil, err
	}
	bad := func(s string) (any, error) { return nil, &vmproto.Error{Code: "bad_request", Msg: s} }
	if m.T == "exec.read" {
		// Reads can wait for data or exit. Allow cancellation and replacement
		// to progress while the worker is still running.
		j.guestMu.Unlock()
		var q vmproto.ExecRead
		if m.Decode(&q) != nil || q.Validate() != nil {
			return bad(m.T)
		}
		call, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(g.life, cancel)
		defer stop()
		defer cancel()
		return j.history.Read(call, q)
	}
	released := false
	defer func() {
		if !released {
			j.guestMu.Unlock()
		}
	}()
	switch m.T {
	case "setup":
		// The agent clears ready before decoding replacement settings. Invalid
		// policy regions are filtered in the outer station, before this call.
		g.configured = false
		var q vmproto.Setup
		if m.Decode(&q) != nil || q.Validate() != nil || !ValidGuestRegion(proto.WorkspaceRegion{Timezone: q.TZ, Locale: q.Lang}) {
			return bad("setup")
		}
		// The original helper reports file warnings without rejecting setup.
		// Map /home/dev only to the explicitly opened private replay home.
		j.store.mu.Lock()
		g.toolProxyStatus = configureToolFiles(j.store.root)
		j.store.mu.Unlock()
		g.setup = q
		g.configured = true
		return vmproto.SetupResult{TZ: q.TZ, Lang: q.Lang}, nil
	case "shutdown":
		if !g.stopping {
			g.stopping = true
			g.configured = false
			g.cancel()
			g.dropSyncLocked()
			j.mu.Lock()
			j.cancelActiveLocked()
			j.mu.Unlock()
		}
		return nil, nil
	case "exec.signal":
		var q vmproto.ExecSignal
		if m.Decode(&q) != nil || q.Validate() != nil {
			return bad(m.T)
		}
		return j.execSignal(q)
	case "sync.project":
		if !g.configured {
			return nil, &vmproto.Error{Code: "setup_required", Msg: "workspace settings required"}
		}
		var q vmproto.ProjectSyncRequest
		if m.Decode(&q) != nil || q.Validate() != nil {
			return bad(m.T)
		}
		r, err := j.store.Apply(q)
		if err != nil {
			return nil, syncWireError(err)
		}
		return r, nil
	case "exec.start", "disk.limit", "toolchain.start", "toolchain.inventory", "toolchain.pending", "toolchain.failures":
		if !g.configured {
			return nil, &vmproto.Error{Code: "setup_required", Msg: "workspace settings required"}
		}
	default:
		return bad(fmt.Sprintf("unknown request %q", m.T))
	}
	switch m.T {
	case "disk.limit":
		var q vmproto.DiskLimit
		if m.Decode(&q) != nil || q.GB < 10 || q.GB > 65536 {
			return bad("invalid disk limit")
		}
		g.diskGB = q.GB
		return vmproto.DiskLimitResult{GB: g.diskGB}, nil
	case "exec.start":
		var q vmproto.ExecStart
		if m.Decode(&q) != nil || q.Validate() != nil {
			return bad(m.T)
		}
		return j.execStartForSetup(q, g.setup)
	case "toolchain.start":
		var q vmproto.ToolchainStart
		if m.Decode(&q) != nil || (vmproto.ExecRead{ID: q.ID}).Validate() != nil || q.Validate() != nil {
			return bad("invalid toolchain request")
		}
		call, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(g.life, cancel)
		j.guestMu.Unlock()
		released = true
		defer stop()
		defer cancel()
		return j.toolchainStartContext(call, q.ID, q.ToolchainRequest)
	}
	var q vmproto.ToolInventoryQuery
	if m.T == "toolchain.inventory" && (m.Decode(&q) != nil || len(q.After) > 140) {
		return bad("invalid inventory cursor")
	}
	if m.T == "toolchain.pending" {
		return j.needsToolRestore(time.Now()), nil
	}
	t, e := j.readToolState()
	if e != nil {
		return nil, &vmproto.Error{Code: "internal", Msg: "工具链记录无效"}
	}
	if m.T == "toolchain.failures" {
		return t.failures(), nil
	}
	return t.inventory(q.After), nil
}
func syncWireError(err error) error {
	var typed *vmproto.Error
	if errors.As(err, &typed) {
		return typed
	}
	if errors.Is(err, ErrExpired) {
		return &vmproto.Error{Code: "sync_expired", Msg: "找不到这次同步，请重新运行 pc sync"}
	}
	return &vmproto.Error{Code: "sync", Msg: err.Error()}
}

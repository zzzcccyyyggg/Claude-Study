package station

import (
	"context"
	"errors"
	"time"
	"wscompute/proto"
)

// VMLifecycle is the optional host-side boundary for an already-installed VM.
// The default Power controller has no lifecycle attached and remains a pure
// in-memory replay. Implementations must honor ctx cancellation and must not
// accept guest-supplied command fragments.
type VMLifecycle interface {
	State(context.Context, VMTarget) (VMState, error)
	Ensure(context.Context, VMTarget) (VMState, error)
	Stop(context.Context, VMTarget, bool) error
}

// VMLifecycleWaiter is an optional extension for adapters whose normal stop
// request is asynchronous. When present, Power waits for the guest to reach
// the off state before committing its local reservation release or starting a
// restart. Older injected adapters remain valid and keep their existing
// request-only behavior.
type VMLifecycleWaiter interface {
	WaitStopped(context.Context, VMTarget, time.Duration) error
}

const vmStopPollInterval = 250 * time.Millisecond

// A caller without a deadline still needs a bounded shutdown. The value is
// long enough for an orderly libvirt guest shutdown while preventing the
// legacy Stop and ExpireIdle wrappers from waiting forever on a dead guest.
const vmStopTimeout = 90 * time.Second

func vmStopContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, vmStopTimeout)
}

// SetVMLifecycle explicitly attaches or clears the host lifecycle adapter.
func (p *Power) SetVMLifecycle(r VMLifecycle, target VMTarget) error {
	if p == nil {
		return errors.New("nil power controller")
	}
	if r == nil {
		p.lifecycle = nil
		p.target = VMTarget{}
		return nil
	}
	if err := validateVMTarget(target); err != nil {
		return err
	}
	p.lifecycle = r
	p.target = target
	return nil
}

// LifecycleAttached reports whether this controller can touch a host VM.
func (p *Power) LifecycleAttached() bool { return p != nil && p.lifecycle != nil }

func (p *Power) lifecycleEnsure(ctx context.Context) error {
	if p.lifecycle == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	state, err := p.lifecycle.Ensure(ctx, p.target)
	if err != nil {
		return err
	}
	if state != VMStateRunning {
		return &PowerError{"vm_off", "宿主机虚拟机没有进入运行状态"}
	}
	return nil
}

func (p *Power) lifecycleStop(ctx context.Context) error {
	if p.lifecycle == nil {
		return nil
	}
	stopCtx, cancel := vmStopContext(ctx)
	defer cancel()
	if err := p.lifecycle.Stop(stopCtx, p.target, false); err != nil {
		return err
	}
	if waiter, ok := p.lifecycle.(VMLifecycleWaiter); ok {
		return waiter.WaitStopped(stopCtx, p.target, vmStopPollInterval)
	}
	return nil
}

func (p *Power) observedVMState(state VMState) {
	switch state {
	case VMStateRunning:
		p.state = "running"
		// A state sample has no resource fields. Only an unobserved
		// guest needs an initial allocation. A live guest keeps its
		// boot settings, including while recovering from a failed stop.
		if p.allocationMB == 0 && p.cpus == 0 {
			p.allocate()
		}
	case VMStateOff:
		p.state = "off"
		p.allocationMB, p.cpus = 0, 0
		p.applied = proto.WorkspaceRegion{}
	case VMStateStopping:
		p.state = "stopping"
	case VMStatePaused, VMStateCrashed:
		// Neither observation confirms a completed shutdown. A guest
		// with an outstanding charge must not become eligible for reset.
		if p.ReservedMB() != 0 {
			p.state = "stopping"
			return
		}
		p.state = "error"
		p.allocationMB, p.cpus = 0, 0
		p.applied = proto.WorkspaceRegion{}
	}
}

// SyncVMContext reads the host state when a lifecycle adapter is attached.
// A pending manual transaction owns local state, so a poll cannot overwrite it.
func (p *Power) SyncVMContext(ctx context.Context) (VMState, error) {
	if p == nil {
		return "", errors.New("nil power controller")
	}
	if p.lifecycle == nil {
		return VMState(p.State()), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	state, err := p.lifecycle.State(ctx, p.target)
	if err != nil {
		return "", err
	}
	if p.manual == nil {
		p.observedVMState(state)
	}
	return state, nil
}

// ManualContext performs a manual transition while invoking an attached host
// lifecycle. A failed call consumes the local sequence, so late completions
// cannot mutate the current state through AdvanceManual.
func (p *Power) ManualContext(ctx context.Context, now time.Time, action string, confirm bool, access ManualAccess, a GuestActivity) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	seq, err := p.BeginManual(now, action, confirm, access, a)
	if err != nil {
		return nil, err
	}
	states := []string{p.State()}
	fail := func(err error) ([]string, error) {
		_, advanceErr := p.AdvanceManual(now, seq, err)
		if advanceErr != nil {
			return states, advanceErr
		}
		return states, err
	}
	if action == "restart" {
		if err := p.lifecycleStop(ctx); err != nil {
			return fail(err)
		}
		// The old guest has stopped. Cancellation here abandons only
		// the new boot. Never commit against a superseding request.
		if err := ctx.Err(); err != nil && p.manual != nil && p.manualSeq == seq {
			p.manual = nil
			p.observedVMState(VMStateOff)
			return append(states, p.State()), err
		}
		if _, err := p.AdvanceManual(now, seq, nil); err != nil {
			return states, err
		}
		states = append(states, p.State())
		if err := p.lifecycleEnsure(ctx); err != nil {
			return fail(err)
		}
	} else if action == "start" {
		if err := p.lifecycleEnsure(ctx); err != nil {
			return fail(err)
		}
	} else if action == "stop" {
		if err := p.lifecycleStop(ctx); err != nil {
			return fail(err)
		}
	}
	for {
		done, err := p.AdvanceManual(now, seq, nil)
		if err != nil {
			return states, err
		}
		states = append(states, p.State())
		if done {
			return states, nil
		}
	}
}

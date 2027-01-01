package station

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
	"wscompute/proto"
)

type recordingVMLifecycle struct {
	states  []VMState
	ensures int
	stops   int
	last    VMTarget
	err     error
}

type waitingVMLifecycle struct {
	recordingVMLifecycle
	waits   int
	waitErr error
	waitCtx context.Context
}

func (r *waitingVMLifecycle) WaitStopped(ctx context.Context, target VMTarget, interval time.Duration) error {
	r.waits++
	r.waitCtx = ctx
	if target.Name != "workspace-vm" || interval != vmStopPollInterval {
		return errors.New("invalid wait arguments")
	}
	return r.waitErr
}

func (r *recordingVMLifecycle) State(_ context.Context, target VMTarget) (VMState, error) {
	r.last = target
	if r.err != nil {
		return "", r.err
	}
	if len(r.states) == 0 {
		return VMStateOff, nil
	}
	state := r.states[0]
	r.states = r.states[1:]
	return state, nil
}

func (r *recordingVMLifecycle) Ensure(_ context.Context, target VMTarget) (VMState, error) {
	r.ensures++
	r.last = target
	if r.err != nil {
		return "", r.err
	}
	return VMStateRunning, nil
}

func (r *recordingVMLifecycle) Stop(_ context.Context, target VMTarget, force bool) error {
	if force {
		return errors.New("unexpected force stop")
	}
	r.stops++
	r.last = target
	return r.err
}

func TestPowerLifecycleIsOptInAndContextBound(t *testing.T) {
	profile, status := testProfile()
	now := time.Unix(42, 0)
	p := NewPower(profile, status, now)
	if p.LifecycleAttached() {
		t.Fatal("default power must remain offline")
	}
	if _, err := p.EnsureContext(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	r := &recordingVMLifecycle{}
	if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	if !p.LifecycleAttached() {
		t.Fatal("lifecycle was not attached")
	}
	if _, err := p.StopContext(context.Background(), GuestActivity{}); err != nil {
		t.Fatal(err)
	}
	if r.stops != 1 || r.last.Name != "workspace-vm" {
		t.Fatalf("stop calls=%d target=%q", r.stops, r.last.Name)
	}
	if _, err := p.EnsureContext(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if r.ensures != 1 || p.State() != "running" {
		t.Fatalf("ensure calls=%d state=%s", r.ensures, p.State())
	}
	if err := p.SetVMLifecycle(nil, VMTarget{}); err != nil || p.LifecycleAttached() {
		t.Fatal(err, p.LifecycleAttached())
	}
}

func TestPowerLifecycleFailureDoesNotCommitLocalState(t *testing.T) {
	profile, status := testProfile()
	p := NewPower(profile, status, time.Unix(42, 0))
	r := &recordingVMLifecycle{err: errors.New("host unavailable")}
	if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.EnsureContext(context.Background(), time.Unix(42, 0)); !errors.Is(err, r.err) {
		t.Fatalf("error=%v", err)
	}
	if p.State() != "off" || p.ReservedMB() != 0 {
		t.Fatalf("local state changed after failed ensure: state=%s reserved=%d", p.State(), p.ReservedMB())
	}
}

func TestManualContextUsesAttachedLifecycle(t *testing.T) {
	profile, status := testProfile()
	p := NewPower(profile, status, time.Unix(42, 0))
	r := &recordingVMLifecycle{}
	if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	states, err := p.ManualContext(context.Background(), time.Unix(42, 0), "start", false, ownerAccess, GuestActivity{})
	if err != nil || len(states) != 3 || states[len(states)-1] != "running" || r.ensures != 1 {
		t.Fatalf("states=%v err=%v ensures=%d", states, err, r.ensures)
	}
	states, err = p.ManualContext(context.Background(), time.Unix(42, 0), "stop", true, ownerAccess, GuestActivity{})
	if err != nil || len(states) != 2 || states[len(states)-1] != "off" || r.stops != 1 {
		t.Fatalf("states=%v err=%v stops=%d", states, err, r.stops)
	}
}

func TestPowerLifecycleWaitsForAsynchronousStop(t *testing.T) {
	profile, status := testProfile()
	p := NewPower(profile, status, time.Unix(42, 0))
	r := &waitingVMLifecycle{}
	if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.EnsureContext(context.Background(), time.Unix(42, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.StopContext(context.Background(), GuestActivity{}); err != nil {
		t.Fatal(err)
	}
	if r.stops != 1 || r.waits != 1 || p.State() != "off" {
		t.Fatalf("stops=%d waits=%d state=%s", r.stops, r.waits, p.State())
	}
}

func TestPowerLifecycleBoundsBackgroundShutdown(t *testing.T) {
	profile, status := testProfile()
	p := NewPower(profile, status, time.Unix(42, 0))
	r := &waitingVMLifecycle{}
	if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.EnsureContext(context.Background(), time.Unix(42, 0)); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if _, err := p.StopContext(context.Background(), GuestActivity{}); err != nil {
		t.Fatal(err)
	}
	deadline, ok := r.waitCtx.Deadline()
	if !ok || deadline.Before(started.Add(89*time.Second)) || deadline.After(started.Add(91*time.Second)) {
		t.Fatalf("background wait deadline=%v started=%v", deadline, started)
	}
}

func TestPowerLifecyclePreservesCallerShutdownDeadline(t *testing.T) {
	profile, status := testProfile()
	p := NewPower(profile, status, time.Unix(42, 0))
	r := &waitingVMLifecycle{}
	if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.EnsureContext(context.Background(), time.Unix(42, 0)); err != nil {
		t.Fatal(err)
	}
	caller, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	want, _ := caller.Deadline()
	if _, err := p.StopContext(caller, GuestActivity{}); err != nil {
		t.Fatal(err)
	}
	got, ok := r.waitCtx.Deadline()
	if !ok || !got.Equal(want) {
		t.Fatalf("caller deadline=%v got=%v ok=%v", want, got, ok)
	}
}

func TestPowerLifecycleWaitFailureKeepsLocalReservation(t *testing.T) {
	profile, status := testProfile()
	p := NewPower(profile, status, time.Unix(42, 0))
	want := errors.New("guest did not stop")
	r := &waitingVMLifecycle{waitErr: want}
	if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.EnsureContext(context.Background(), time.Unix(42, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.StopContext(context.Background(), GuestActivity{}); !errors.Is(err, want) {
		t.Fatalf("stop error=%v", err)
	}
	if p.State() != "running" || p.ReservedMB() == 0 || r.waits != 1 {
		t.Fatalf("state=%s reserved=%d waits=%d", p.State(), p.ReservedMB(), r.waits)
	}
}

func TestExpireIdleContextUsesAttachedLifecycle(t *testing.T) {
	profile, status := testProfile()
	now := time.Unix(100, 0)
	p := NewPower(profile, status, now)
	r := &recordingVMLifecycle{}
	if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.EnsureContext(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	states, err := p.ExpireIdleContext(context.Background(), now.Add(11*time.Minute), GuestActivity{})
	if err != nil || !slices.Equal(states, []string{"stopping", "off"}) {
		t.Fatalf("states=%v err=%v", states, err)
	}
	if r.stops != 1 || r.last.Name != "workspace-vm" {
		t.Fatalf("lifecycle stops=%d target=%q", r.stops, r.last.Name)
	}
}

type canceledStopVMLifecycle struct{}

func (canceledStopVMLifecycle) State(context.Context, VMTarget) (VMState, error) {
	return VMStateRunning, nil
}
func (canceledStopVMLifecycle) Ensure(context.Context, VMTarget) (VMState, error) {
	return VMStateRunning, nil
}
func (canceledStopVMLifecycle) Stop(ctx context.Context, _ VMTarget, _ bool) error {
	return ctx.Err()
}

func TestExpireIdleContextReturnsLifecycleCancellation(t *testing.T) {
	profile, status := testProfile()
	now := time.Unix(100, 0)
	p := NewPower(profile, status, now)
	if err := p.SetVMLifecycle(canceledStopVMLifecycle{}, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.EnsureContext(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	states, err := p.ExpireIdleContext(ctx, now.Add(11*time.Minute), GuestActivity{})
	if !errors.Is(err, context.Canceled) || len(states) != 0 || p.State() != "running" {
		t.Fatalf("states=%v err=%v state=%s", states, err, p.State())
	}
}

func TestPowerContextCancellationDoesNotCommitLocalState(t *testing.T) {
	profile, status := testProfile()
	now := time.Unix(100, 0)
	p := NewPower(profile, status, now)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if states, err := p.EnsureContext(ctx, now); !errors.Is(err, context.Canceled) || len(states) != 0 || p.State() != "off" {
		t.Fatalf("ensure states=%v err=%v state=%s", states, err, p.State())
	}
	if _, err := p.EnsureContext(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if states, err := p.StopContext(ctx, GuestActivity{}); !errors.Is(err, context.Canceled) || len(states) != 0 || p.State() != "running" {
		t.Fatalf("stop states=%v err=%v state=%s", states, err, p.State())
	}
}

func TestSetRegionContextCancellationRestoresRegion(t *testing.T) {
	profile, status := testProfile()
	now := time.Unix(100, 0)
	status.VMState = "running"
	p := NewPower(profile, status, now)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	want := proto.WorkspaceRegion{Timezone: "UTC", Locale: "en_US"}
	if states, err := p.SetRegionContext(ctx, now, want); !errors.Is(err, context.Canceled) || len(states) != 0 {
		t.Fatalf("states=%v err=%v", states, err)
	}
	if p.profile.Region != profile.Region {
		t.Fatalf("region changed after cancellation: got=%+v want=%+v", p.profile.Region, profile.Region)
	}
}

func TestSetVMLifecycleRejectsUntrustedTarget(t *testing.T) {
	profile, status := testProfile()
	p := NewPower(profile, status, time.Unix(42, 0))
	for _, name := range []string{"", "-guest", "guest name", "guest/one", "guest\n"} {
		if err := p.SetVMLifecycle(&recordingVMLifecycle{}, VMTarget{Name: name}); !errors.Is(err, ErrVMTarget) {
			t.Fatalf("name=%q err=%v", name, err)
		}
	}
}

func TestVMUIHandleContextRoutesLifecycle(t *testing.T) {
	ui, now := testVMUI()
	r := &recordingVMLifecycle{}
	if err := ui.Power.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	if reply := ui.HandleContext(context.Background(), now, "POST", "/api/vm/start", []byte("{}")); reply.Status != 200 {
		t.Fatalf("start status=%d body=%s", reply.Status, reply.Body)
	}
	if r.ensures != 1 || ui.Power.State() != "running" {
		t.Fatalf("ensure calls=%d state=%s", r.ensures, ui.Power.State())
	}
	if reply := ui.HandleContext(context.Background(), now, "POST", "/api/vm/stop", []byte(`{"confirm":true}`)); reply.Status != 200 {
		t.Fatalf("stop status=%d body=%s", reply.Status, reply.Body)
	}
	if r.stops != 1 || ui.Power.State() != "off" {
		t.Fatalf("stop calls=%d state=%s", r.stops, ui.Power.State())
	}
}

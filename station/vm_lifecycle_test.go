package station

import (
	"context"
	"errors"
	"testing"
	"time"
)

type recordingVMLifecycle struct {
	states  []VMState
	ensures int
	stops   int
	last    VMTarget
	err     error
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

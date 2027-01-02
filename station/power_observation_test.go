package station

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestPowerObservedAllocationUntilRestart(t *testing.T) {
	for _, mb := range []int{1024, 3072} {
		t.Run(fmt.Sprint(mb), func(t *testing.T) {
			ui, now := testVMUI()
			p := ui.Power
			r := &recordingVMLifecycle{states: []VMState{VMStateRunning, VMStateRunning}}
			if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
				t.Fatal(err)
			}
			fieldsOf(t, ui.Handle(now, "POST", "/api/vm/start", []byte("{}")))
			fieldsOf(t, saveOwner(t, ui, now, []string{"native"}, false, 4096, nil))
			fieldsOf(t, ui.Handle(now, "POST", "/api/vm/config", []byte(fmt.Sprintf(`{"memory_mb":%d}`, mb))))
			check := func(memory, cpus int, pending bool) {
				t.Helper()
				state := fieldsOf(t, ui.Handle(now, "GET", "/api/state", nil))
				cfg := fieldsOf(t, ui.Handle(now, "GET", "/api/vm/config", nil))
				if state["vm_state"] != "running" || state["vm_memory_mb"] != float64(memory) || state["vm_cpus"] != float64(cpus) ||
					cfg["memory_mb"] != float64(mb) || cfg["running_memory_mb"] != float64(memory) || cfg["cpus"] != float64(cpus) ||
					p.View(ui.Activity).MemoryPending() != pending || p.ReservedMB() != memory+QEMUReserveMB ||
					p.Budget(0).PerTaskMB != (4096-memory-QEMUReserveMB)/4 {
					t.Fatalf("reported memory=%v CPUs=%v planned=%v reserved=%d budget=%+v", state["vm_memory_mb"], state["vm_cpus"], cfg["memory_mb"], p.ReservedMB(), p.Budget(0))
				}
			}
			check(2048, 6, true)
			for range 2 {
				if got, err := p.SyncVMContext(t.Context()); err != nil || got != VMStateRunning {
					t.Fatal(got, err)
				}
				check(2048, 6, true)
			}
			fieldsOf(t, ui.Handle(now, "POST", "/api/vm/restart", []byte(`{"confirm":true}`)))
			check(mb, 4, false)
			if r.ensures != 2 || r.stops != 1 {
				t.Fatal("polling caused a lifecycle action", r)
			}
		})
	}
}

func TestPowerObservedUnconfirmedStop(t *testing.T) {
	for _, action := range []string{"stop", "restart"} {
		for _, fail := range []string{"request", "wait"} {
			t.Run(action+"/"+fail, func(t *testing.T) {
				ui, now := testVMUI()
				p := ui.Power
				r := &waitingVMLifecycle{}
				if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
					t.Fatal(err)
				}
				fieldsOf(t, ui.Handle(now, "POST", "/api/vm/start", []byte("{}")))
				fieldsOf(t, ui.Handle(now, "POST", "/api/vm/config", []byte(`{"memory_mb":3072}`)))
				ui.Activity = GuestActivity{Jobs: 1}
				ui.Work = []ControlActivity{{Kind: "native", State: "running"}}
				if fail == "request" {
					r.err = errors.New("stop failed")
				} else {
					r.waitErr = context.DeadlineExceeded
				}
				resp := ui.HandleContext(t.Context(), now, "POST", "/api/vm/"+action, []byte(`{"confirm":true}`))
				if resp.Status != 409 || resp.Header["X-VM-Confirm"] != "" || r.stops != 1 || r.ensures != 1 ||
					(r.waits == 1) != (fail == "wait") || ui.Activity.Jobs != 1 || len(ui.Work) != 1 {
					t.Fatal("unconfirmed action", resp, r)
				}
				check := func(state string, memory int) {
					t.Helper()
					v := p.View(ui.Activity)
					want := 0
					if memory > 0 {
						want = memory + QEMUReserveMB
					}
					if v.State != state || v.RunningMemoryMB != memory || v.MemoryMB != 3072 || p.ReservedMB() != want ||
						v.CanClear != (state == "off") || v.CanRestart != (state == "running") || p.manual != nil {
						t.Fatalf("expected %s, %d MB, got %+v, reserved=%d", state, memory, v, p.ReservedMB())
					}
				}
				check("stopping", 2048)
				if _, err := p.AdvanceManual(now, p.manualSeq, nil); err == nil {
					t.Fatal("late stop acknowledged")
				}
				if _, err := p.Ensure(now); err == nil || r.ensures != 1 {
					t.Fatal("started while shutdown was unresolved")
				}
				r.err = errors.New("state unavailable")
				if _, err := p.SyncVMContext(t.Context()); !errors.Is(err, r.err) {
					t.Fatal(err)
				}
				check("stopping", 2048)
				r.err = nil
				for _, event := range []struct {
					observed VMState
					state    string
					memory   int
				}{
					{VMStateStopping, "stopping", 2048}, {VMStatePaused, "stopping", 2048},
					{VMStateCrashed, "stopping", 2048}, {VMStateRunning, "running", 2048},
					{VMStateOff, "off", 0}, {VMStateRunning, "running", 3072},
				} {
					r.states = []VMState{event.observed}
					if seen, err := p.SyncVMContext(t.Context()); err != nil || seen != event.observed {
						t.Fatal("lost raw observation", seen, err)
					}
					check(event.state, event.memory)
				}
			})
		}
	}
}

func TestPowerObservedManualCancellation(t *testing.T) {
	for _, action := range []string{"start", "stop", "restart"} {
		t.Run(action, func(t *testing.T) {
			profile, initial := testProfile()
			now := time.Unix(42, 0)
			if action != "start" {
				initial.VMState = "running"
			}
			p := NewPower(profile, initial, now)
			r := &recordingVMLifecycle{}
			if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
				t.Fatal(err)
			}
			before := p.View(GuestActivity{})
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			states, err := p.ManualContext(ctx, now, action, true, ownerAccess, GuestActivity{})
			if !errors.Is(err, context.Canceled) || len(states) != 0 || r.ensures != 0 || r.stops != 0 ||
				p.View(GuestActivity{}) != before || p.manual != nil {
				t.Fatal("cancelled action changed state", states, err, r, p.State())
			}
		})
	}
}

type cancelledAfterStop struct {
	recordingVMLifecycle
	cancel context.CancelFunc
}

func (r *cancelledAfterStop) WaitStopped(context.Context, VMTarget, time.Duration) error {
	r.cancel()
	return nil
}

func TestPowerObservedConfirmedStopCancelledRestart(t *testing.T) {
	profile, initial := testProfile()
	now := time.Unix(42, 0)
	initial.VMState = "running"
	p := NewPower(profile, initial, now)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &cancelledAfterStop{cancel: cancel}
	if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	states, err := p.ManualContext(ctx, now, "restart", true, ownerAccess, GuestActivity{})
	if !errors.Is(err, context.Canceled) || !slices.Equal(states, []string{"stopping", "off"}) ||
		r.stops != 1 || r.ensures != 0 || p.State() != "off" || p.ReservedMB() != 0 || p.manual != nil {
		t.Fatal("confirmed stop did not commit", states, err, p.State(), r)
	}
}

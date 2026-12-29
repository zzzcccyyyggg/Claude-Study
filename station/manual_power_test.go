package station

import (
	"errors"
	"slices"
	"testing"
	"time"
)

var ownerAccess = ManualAccess{Online: true, NativeEffective: true}

func TestManualBootFailureAndRetry(t *testing.T) {
	profile, status := testProfile()
	now := time.Unix(42, 0)
	p := NewPower(profile, status, now)
	for _, a := range []ManualAccess{{}, {Online: true}, {Online: true, Disconnected: true, NativeEffective: true}} {
		if _, err := p.BeginManual(now, "start", true, a, GuestActivity{}); err == nil || p.State() != "off" || p.ReservedMB() != 0 {
			t.Fatal(a, err)
		}
	}
	seq, e := p.BeginManual(now, "start", false, ownerAccess, GuestActivity{})
	if e != nil || p.State() != "starting" {
		t.Fatal(seq, e)
	}
	fail := errors.New("test boot failure")
	if done, e := p.AdvanceManual(now, seq, fail); !done || !errors.Is(e, fail) || p.State() != "error" || p.ReservedMB() != 0 {
		t.Fatal(done, e, p)
	}
	if _, e := p.Ensure(now); e == nil {
		t.Fatal("automatic retry")
	}
	phases, e := p.Manual(now, "start", false, ownerAccess, GuestActivity{})
	if e != nil || !slices.Equal(phases, []string{"starting", "configuring", "running"}) || p.ReservedMB() != 2560 {
		t.Fatal(phases, e, p)
	}
}
func TestManualCancelIgnoresLateCompletion(t *testing.T) {
	for _, configuring := range []bool{false, true} {
		profile, status := testProfile()
		now := time.Unix(42, 0)
		p := NewPower(profile, status, now)
		old, e := p.BeginManual(now, "start", false, ownerAccess, GuestActivity{})
		if e != nil {
			t.Fatal(e)
		}
		if configuring {
			if done, e := p.AdvanceManual(now, old, nil); done || e != nil || p.State() != "configuring" {
				t.Fatal(done, e, p.State())
			}
		}
		if _, e := p.Ensure(now); e == nil {
			t.Fatal("automatic boot displaced manual transition")
		}
		stop, e := p.BeginManual(now, "stop", false, ManualAccess{}, GuestActivity{})
		if e != nil || stop == old || p.State() != "stopping" {
			t.Fatal(e, stop, p)
		}
		if _, e := p.BeginManual(now, "stop", true, ownerAccess, GuestActivity{}); e == nil || NeedsVMConfirmation(e) {
			t.Fatal(e)
		}
		if _, e := p.AdvanceManual(now, old, nil); e == nil || p.State() != "stopping" {
			t.Fatal(e, p.State())
		}
		if done, e := p.AdvanceManual(now, stop, nil); !done || e != nil || p.State() != "off" || p.ReservedMB() != 0 {
			t.Fatal(done, e, p)
		}
		if _, e := p.AdvanceManual(now, old, errors.New("late error")); e == nil || p.State() != "off" {
			t.Fatal(e, p.State())
		}
	}
}
func TestOwnerStopRechecksAllLeases(t *testing.T) {
	for _, a := range []GuestActivity{{Jobs: 1}, {Copies: 1}, {Ports: 1}} {
		profile, status := testProfile()
		status.VMState = "running"
		now := time.Unix(42, 0)
		p := NewPower(profile, status, now)
		before := p.View(GuestActivity{})
		_, e := p.Manual(now, "stop", false, ownerAccess, a)
		if !NeedsVMConfirmation(e) || p.View(GuestActivity{}) != before {
			t.Fatal(a, e, p)
		}
		states, e := p.Manual(now, "stop", true, ownerAccess, a)
		if e != nil || !slices.Equal(states, []string{"stopping", "off"}) || p.ReservedMB() != 0 {
			t.Fatal(a, e, states)
		}
	}
}
func TestPendingResourcesCommitAtRestart(t *testing.T) {
	profile, status := testProfile()
	status.VMState = "running"
	now := time.Unix(42, 0)
	p := NewPower(profile, status, now)
	a := GuestActivity{Copies: 1}
	if e := p.Save(VMResourcePatch{MemoryMB: copyValue(3072), DiskGB: copyValue(44)}, a); e != nil {
		t.Fatal(e)
	}
	before := p.View(a)
	if !before.MemoryPending() || before.MemoryMB != 3072 || before.RunningMemoryMB != 2048 || p.ReservedMB() != 2560 {
		t.Fatal(before)
	}
	if e := p.Save(VMResourcePatch{MemoryMB: copyValue(2048), IdleMinutes: copyValue(30), DiskGB: copyValue(59)}, a); e == nil || p.View(a) != before {
		t.Fatal(e, p.View(a))
	}
	if _, e := p.Manual(now, "restart", false, ownerAccess, a); !NeedsVMConfirmation(e) || p.View(a) != before {
		t.Fatal(e, p.View(a))
	}
	if _, e := p.Manual(now, "restart", true, ManualAccess{}, a); e == nil || p.View(a) != before {
		t.Fatal(e, p.View(a))
	}
	states, e := p.Manual(now, "restart", true, ownerAccess, a)
	after := p.View(GuestActivity{})
	if e != nil || !slices.Equal(states, []string{"stopping", "starting", "configuring", "running"}) || after.MemoryPending() || after.RunningMemoryMB != 3072 || p.ReservedMB() != 3584 {
		t.Fatal(states, e, after)
	}
}

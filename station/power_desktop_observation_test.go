package station

import (
	"errors"
	"testing"
)

func TestPowerObservedDesktopBoots(t *testing.T) {
	for _, mode := range []string{"auto", "observed", "starting", "configuring", "repeat", "failed-stop", "failed-restart"} {
		t.Run(mode, func(t *testing.T) {
			v := newViewerCase(t)
			if mode == "starting" || mode == "configuring" {
				profile, status := testProfile()
				status.VMState = mode
				v.ui.Power = NewPower(profile, status, v.now)
			}
			p := v.ui.Power
			r := &waitingVMLifecycle{}
			if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
				t.Fatal(err)
			}
			v.control("config", `{"memory_mb":3072}`)
			if mode == "repeat" || mode == "failed-stop" || mode == "failed-restart" {
				v.control("start", "{}")
			}
			v.control("prepare-desktop", "{}")
			before := p.bootSeq
			check := func(want string) {
				t.Helper()
				state := fieldsOf(t, v.m.Handle(v.now, v.ui, "GET", "/api/state", nil))
				cfg := fieldsOf(t, v.m.Handle(v.now, v.ui, "GET", "/api/vm/config", nil))
				if state["vm_desktop"] != want || cfg["desktop_state"] != want {
					t.Fatalf("home=%v config=%v want %s", state["vm_desktop"], cfg["desktop_state"], want)
				}
			}
			observe := func(value VMState) {
				t.Helper()
				r.states = []VMState{value}
				if seen, err := p.SyncVMContext(t.Context()); err != nil || seen != value {
					t.Fatal(seen, err)
				}
			}
			check("ready")
			want := "ready"
			switch mode {
			case "auto":
				if _, err := p.EnsureContext(t.Context(), v.now); err != nil {
					t.Fatal(err)
				}
				want = "attached"
			case "observed", "starting", "configuring":
				observe(VMStateRunning)
				want = "attached"
			case "failed-stop", "failed-restart":
				action := mode[len("failed-"):]
				r.waitErr = errors.New("guest still running")
				if _, err := p.ManualContext(t.Context(), v.now, action, true, ownerAccess, GuestActivity{}); !errors.Is(err, r.waitErr) {
					t.Fatal("expected failed shutdown", err)
				}
				r.waitErr = nil
			}
			for range 2 {
				observe(VMStateRunning)
				if states, err := p.EnsureContext(t.Context(), v.now); err != nil || len(states) != 0 {
					t.Fatal("duplicate boot", states, err)
				}
				check(want)
			}
			wantBoot := before
			if want == "attached" {
				wantBoot++
			}
			if p.bootSeq != wantBoot {
				t.Fatal("unexpected boot count", p.bootSeq, wantBoot)
			}
			v.key = v.post("/claim", v.open(), "{}", 200)["session"].(string)
			if want == "ready" {
				v.post("/ticket", v.key, testDesk, 409)
			} else {
				v.ticket(testDesk)
			}
			// No viewer poll between these two observations. A window
			// from the previous guest must still be invalidated.
			observe(VMStateOff)
			observe(VMStateRunning)
			if p.bootSeq != wantBoot+1 {
				t.Fatal("new boot not counted exactly once")
			}
			check("attached")
			v.post("/ping", v.key, "{}", 403)
			v.key = v.post("/claim", v.open(), "{}", 200)["session"].(string)
			v.ticket(testDesk)
		})
	}
}

func TestPowerObservedPendingManual(t *testing.T) {
	for _, action := range []string{"start", "restart"} {
		t.Run(action, func(t *testing.T) {
			v := newViewerCase(t)
			p := v.ui.Power
			if action == "restart" {
				v.control("start", "{}")
			}
			v.control("prepare-desktop", "{}")
			r := &recordingVMLifecycle{}
			before := p.bootSeq
			if err := p.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
				t.Fatal(err)
			}
			seq, err := p.BeginManual(v.now, action, true, ownerAccess, GuestActivity{})
			if err != nil {
				t.Fatal(err)
			}
			phases := []string{"starting", "configuring"}
			if action == "restart" {
				phases = append([]string{"stopping"}, phases...)
			}
			for i, phase := range phases {
				r.states = []VMState{VMStateRunning}
				if _, err := p.SyncVMContext(t.Context()); err != nil || p.State() != phase || p.bootSeq != before || v.m.desktopLayerStatus(v.ui) != "ready" {
					t.Fatal("poll displaced the pending operation", p.State(), err)
				}
				if done, err := p.AdvanceManual(v.now, seq, nil); err != nil || done != (i == len(phases)-1) {
					t.Fatal("unexpected manual transition", phase, done, err)
				}
			}
			if p.State() != "running" || p.bootSeq != before+1 || v.m.desktopLayerStatus(v.ui) != "attached" || r.ensures != 0 || r.stops != 0 {
				t.Fatal("did not observe completed boot")
			}
		})
	}
}

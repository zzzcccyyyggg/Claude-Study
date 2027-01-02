package station

import (
	"errors"
	"testing"
	"time"
)

type testVMCharge struct {
	active, attempts, releases int
	reject                     error
}

func (c *testVMCharge) ReserveVM(mb int) error {
	c.attempts++
	if c.reject != nil {
		return c.reject
	}
	if c.active != 0 {
		return errors.New("already reserved")
	}
	c.active = mb
	return nil
}

func (c *testVMCharge) ReleaseVM() {
	c.active = 0
	c.releases++
}

func TestPowerReservationRollback(t *testing.T) {
	h, st := testProfile()
	now := time.Unix(42, 0)
	p := NewPower(h, st, now)
	host := &recordingVMLifecycle{err: errors.New("host unavailable")}
	if err := p.SetVMLifecycle(host, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	q := &testVMCharge{reject: errors.New("worker running")}
	start := func() error {
		_, err := p.EnsureWithReservation(t.Context(), now, q)
		return err
	}
	if err := start(); !errors.Is(err, q.reject) || host.ensures != 0 || q.releases != 0 || p.State() != "off" {
		t.Fatal("host started before admission", err, *q)
	}
	q.reject = nil
	if err := start(); !errors.Is(err, host.err) || host.ensures != 1 || q.releases != 1 || q.active != 0 || p.ReservedMB() != 0 || p.State() != "off" {
		t.Fatal("boot rollback", err, *q)
	}
	host.err = nil
	if err := start(); err != nil || q.active != 2560 || p.ReservedMB() != q.active || p.State() != "running" {
		t.Fatal("retry", err, *q)
	}
	if err := start(); err != nil || q.attempts != 3 || q.releases != 1 || host.ensures != 2 {
		t.Fatal("double reservation", err, *q)
	}
	p.SetResourceLimits(Settings{MaxJobs: 2, CPUPercent: 50, MemoryMB: 2048})
	if p.ReservedMB() != 2560 || p.Budget(0).Jobs != 0 {
		t.Fatal("hot settings rewrote allocation")
	}
	host.err = errors.New("cannot confirm stop")
	if _, err := p.StopContext(t.Context(), GuestActivity{}); !errors.Is(err, host.err) || p.ReservedMB() != q.active || p.State() != "running" {
		t.Fatal("released before confirmation", err, *q)
	}
}

func TestPowerReservationIntegerThresholds(t *testing.T) {
	for n := 1; n <= 16; n++ {
		limits := Settings{MaxJobs: n, MemoryMB: 4096}
		minimum := 512 / n * n
		for _, left := range []int{-1, 0, minimum - 1, minimum, 511, 512, 513} {
			got := limits.TaskBudget(16384, 16, limits.MemoryMB-left, 0)
			want := n
			if left < minimum {
				want = 0
			}
			if got.Jobs != want || got.PerTaskMB != max(left, 0)/n {
				t.Fatal(n, left, got, want)
			}
		}
	}
}

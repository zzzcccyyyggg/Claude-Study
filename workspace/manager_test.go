package workspace

import (
	"errors"
	"slices"
	"sync"
	"testing"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func create(t *testing.T, m *Manager, req CreateRequest) Record {
	t.Helper()
	r, e := m.Create(req)
	must(t, e)
	return r
}
func pair(t *testing.T, m *Manager, w Record, name string) Record {
	t.Helper()
	c := create(t, m, CreateRequest{Role: Comm, Target: w.ID, Contact: name})
	must(t, m.EnableLink(c.ID))
	must(t, m.Start(w.ID))
	must(t, m.Start(c.ID))
	must(t, m.Pair(c.ID))
	return c
}
func TestAllocationRetentionAndGroups(t *testing.T) {
	l := Limits{PortGroup: 2, UnavailableIDs: []string{"ws01"}, UnavailableUsers: []string{"taken"}, ReservedPorts: []int{8769}}
	m := NewWithLimits(l)
	l.UnavailableIDs[0] = "ws02"
	a, e := m.Allocate(CreateRequest{User: "demo-work", RequireMihomo: true})
	must(t, e)
	if a.ID != "ws02" || a.CIDR != "10.200.1.0/24" || a.Port != 8768 || a.User != "demo-work" || a.State != "allocating" || a.Role != Work || a.CPUs != 2 || a.MemoryMB != 3072 || !a.EgressPending {
		t.Fatal(a)
	}
	if m.Start(a.ID) == nil {
		t.Fatal("started before provisioning")
	}
	must(t, m.Provision(a.ID))
	must(t, m.Start(a.ID))
	must(t, m.Stop(a.ID))
	if !slices.Equal(m.History(a.ID), []string{"allocating", "provisioning", "stopped", "starting", "running", "stopping", "stopped"}) {
		t.Fatal(m.History(a.ID))
	}
	must(t, m.Destroy(a.ID, true))
	kept, ok := m.Get(a.ID)
	if !ok || kept.State != "destroyed" || !kept.HomeKept || m.Start(a.ID) == nil {
		t.Fatal(kept)
	}
	for _, q := range []CreateRequest{
		{User: "demo-work"}, {User: "taken"}, {User: "root"}, {User: "ws08"}, {User: "ws01f"}, {User: "1x"}, {Role: "bad"}, {Target: a.ID}, {Contact: "A"}, {MemoryMB: 1023}, {CPUs: 9},
		{Role: Comm, Target: a.ID}, {Role: Comm, Target: "ws08"}, {Role: Comm},
	} {
		if _, e = m.Create(q); e == nil {
			t.Fatal(q)
		}
	}
	b := create(t, m, CreateRequest{})
	if b.ID != "ws03" || b.Port != 8770 {
		t.Fatal(b)
	}
	must(t, m.Destroy(a.ID, false))
	replacement := create(t, m, CreateRequest{User: "demo-work"})
	if replacement.ID != a.ID || replacement.Port != a.Port {
		t.Fatal(replacement)
	}
	for _, l := range []Limits{{PortGroup: 4}, {ReservedPorts: []int{6779}}, {PortGroup: 1, ReservedPorts: []int{6768}}} {
		if _, e := NewWithLimits(l).Create(CreateRequest{}); e == nil {
			t.Fatal(l)
		}
	}
}

func TestAdmissionUsesLiveAndPersistedOccupancy(t *testing.T) {
	m := NewWithLimits(Limits{MemoryMB: 7000, MaxRunning: 2, AvailableMB: 3071})
	a := create(t, m, CreateRequest{MemoryMB: 4000})
	b := create(t, m, CreateRequest{MemoryMB: 3000})
	c := create(t, m, CreateRequest{Role: Comm, Target: a.ID})
	must(t, m.Start(a.ID))
	before := m.History(b.ID)
	if !errors.Is(m.Start(b.ID), ErrCapacity) || !slices.Equal(before, m.History(b.ID)) {
		t.Fatal("overcommit or mutated admission state")
	}
	if m.Start(c.ID) != ErrCapacity {
		t.Fatal("missing 512 MiB headroom")
	}
	must(t, m.UpdateCapacity(2, 1, 3072))
	must(t, m.Start(c.ID))
	must(t, m.Fail(a.ID))
	if m.Start(b.ID) != ErrCapacity {
		t.Fatal("failed record with service still running was ignored")
	}
	if status, e := m.Observe(a.ID, Observation{}); status != "absent" || e != nil {
		t.Fatal(status, e)
	}
	must(t, m.Start(b.ID))
	if _, e := m.Observe(b.ID, Observation{}); e != nil {
		t.Fatal(e)
	}
	if m.Start(a.ID) != ErrCapacity {
		t.Fatal("running reservation was dropped")
	}
	must(t, m.Stop(b.ID))
	must(t, m.UpdateCapacity(0, 1, 9000))
	if m.Start(a.ID) != ErrCapacity {
		t.Fatal("zero running slots")
	}
	must(t, m.UpdateCapacity(1, 1, 9000))
	must(t, m.Start(a.ID))
	c2 := create(t, m, CreateRequest{Role: Comm, Target: a.ID})
	if m.Start(c2.ID) != ErrCapacity {
		t.Fatal("comm limit")
	}
	must(t, m.Start(c.ID))
}

func TestConcurrentAllocationAndAdmission(t *testing.T) {
	m := NewWithLimits(Limits{MaxRunning: 2})
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			r, e := m.Create(CreateRequest{MemoryMB: 1024})
			if e == nil {
				e = m.Start(r.ID)
			}
			if e != nil && e != ErrCapacity {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	rows := m.List()
	running := 0
	for i, r := range rows {
		if r.Port != 6768+i {
			t.Fatal(rows)
		}
		if r.State == "running" {
			running++
		}
	}
	if len(rows) != 8 || running != 2 {
		t.Fatal(rows)
	}
}
func TestStateEdgesAndObservedHealth(t *testing.T) {
	for _, edge := range [][2]string{{"", "running"}, {"allocating", "running"}, {"destroyed", "starting"}, {"destroying", "running"}, {"stopped", "running"}, {"bad", "bad"}} {
		if LegalTransition(edge[0], edge[1]) {
			t.Fatal(edge)
		}
	}
	o := Observation{UserExists: true, NetworkPresent: true, ServicePresent: true, ProxyPresent: true, NetworkReady: true, ServiceRunning: true, ProxyRunning: true, HostListeners: 1, Loopback: true, GuestListening: true}
	if o.DerivedState() != "running" {
		t.Fatal(o)
	}
	o.HostListeners++
	if o.DerivedState() != "failed" {
		t.Fatal(o)
	}
	o.ServiceRunning, o.ProxyRunning = false, false
	o.ServiceInactive, o.ProxyInactive = true, true
	if o.DerivedState() != "stopped" {
		t.Fatal(o)
	}
}

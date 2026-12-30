package workspace

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
)

func TestAllocationObservedInventory(t *testing.T) {
	for group := range 4 {
		base := 6768 + group*1000
		m := NewWithLimits(Limits{PortGroup: group, ReservedPorts: []int{base + 3}})
		s := InventorySnapshot{
			PortGroup: group, NetNS: "ws01 (id: 9)\nlegacy", Links: "2: veth-ws02@if8:",
			Users: "ws03:x", DirectoryUsers: "ws04:x", Addresses: "inet 10.200.4.1/24",
			Routes: "10.200.5.0/24", Listeners: fmt.Sprintf("LISTEN 0 5 [::]:%d", base),
			NSListeners:  map[string]string{"legacy": fmt.Sprintf("LISTEN 0 5 *:%d", base+1)},
			Declarations: []InventoryDeclaration{{Kind: "unit", Name: "legacy.service", Text: fmt.Sprintf("10.200.6.1:%d", base+2)}},
			Limits:       fmt.Sprintf("RESERVED_PORTS=%d", base+4),
		}
		o := AllocationObservation{Scans: [2]InventorySnapshot{s, s}, DefaultWasSet: true}
		// A change outside the chosen pair is not a conflict.
		o.Scans[1].Links += "\n4: unused:"
		r, err := m.AllocateObserved(CreateRequest{}, o)
		if err != nil || r.ID != "ws08" || r.CIDR != "10.200.7.0/24" || r.User != "ws08" ||
			r.Port != base+5 || r.State != "allocating" || !r.EgressPending {
			t.Fatal(r, err)
		}
		if _, err = m.CreateObserved(CreateRequest{}, o); !errors.Is(err, ErrCapacity) {
			t.Fatal(err)
		}
		// Observations are not persisted as defaults for unrelated calls.
		next, err := m.Create(CreateRequest{})
		if err != nil || next.ID != "ws01" || next.Port != base || next.EgressPending {
			t.Fatal(next, err)
		}
	}
}

func TestAllocationObservedNoPartialRecord(t *testing.T) {
	m := New()
	before := m.List()
	for _, tc := range []struct {
		obs  AllocationObservation
		code int
		step string
	}{
		{AllocationObservation{Scans: [2]InventorySnapshot{{}, {Users: "ws01"}}}, 4, "分配"},
		{AllocationObservation{Scans: [2]InventorySnapshot{{Limits: "RESERVED_PORTS=6768"}, {}}}, 4, "分配"},
		{AllocationObservation{Scans: [2]InventorySnapshot{{}, {Limits: "RESERVED_PORTS=6776"}}}, 3, "整机准备"},
		{AllocationObservation{Scans: [2]InventorySnapshot{{NetNS: "ws01\nws02\nws03\nws04\nws05\nws06\nws07\nws08"}, {}}, Failed: [2]bool{false, true}}, 6, "清点资源"},
		{AllocationObservation{Failed: [2]bool{true, false}}, 6, "清点资源"},
	} {
		_, err := m.CreateObserved(CreateRequest{}, tc.obs)
		var detail *AllocationError
		if !errors.As(err, &detail) || detail.Code != tc.code || detail.Step != tc.step ||
			m.sequence != 0 || !reflect.DeepEqual(m.List(), before) {
			t.Fatalf("unexpected result %#v", err)
		}
	}
}

func TestAllocationObservedRoleAndUser(t *testing.T) {
	m := New()
	o := AllocationObservation{UserLookup: &[2]int{2, 2}}
	work, err := m.CreateObserved(CreateRequest{User: "study"}, o)
	if err != nil || work.State != "stopped" || work.User != "study" {
		t.Fatal(work, err)
	}
	q := CreateRequest{Role: Comm, Target: work.ID}
	o.OSRelease = "ID=ubuntu\nVERSION_ID=24.04"
	if _, err := m.CreateObserved(q, o); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	o.OSRelease = "ID=ubuntu\nVERSION_ID=22.04"
	comm, err := m.CreateObserved(q, o)
	if err != nil || comm.Contact != "主控" || comm.Target != work.ID || comm.Link == nil {
		t.Fatal(comm, err)
	}
	if err := m.Destroy(work.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err = m.CreateObserved(q, o); !errors.Is(err, ErrDenied) {
		t.Fatal("retired target", err)
	}
	if _, err = m.AllocateObserved(CreateRequest{User: work.User}, o); !errors.Is(err, ErrDenied) {
		t.Fatal("retained username", err)
	}
	for _, pair := range []*[2]int{nil, {0, 2}, {2, 0}, {1, 2}, {2, 1}} {
		o.UserLookup = pair
		if _, err := m.CreateObserved(CreateRequest{User: "example"}, o); err == nil {
			t.Fatal("accepted a conflicting or unverified username", pair)
		}
	}
	next, err := m.AllocateObserved(CreateRequest{}, o)
	if err != nil || next.ID != "ws03" || next.Port != 6770 {
		t.Fatal(next, err)
	}
}

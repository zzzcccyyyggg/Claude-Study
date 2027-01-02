package workspace

import (
	"bytes"
	"maps"
	"testing"
)

func TestPanelWorkAllocations(t *testing.T) {
	m := New()
	a := create(t, m, CreateRequest{User: "demo-work"})
	b := create(t, m, CreateRequest{})
	create(t, m, CreateRequest{Role: Comm, Target: b.ID})
	pins := m.PanelWorkAllocations()
	if len(pins) != 2 || pins[a.ID] == 0 || pins[b.ID] == 0 || pins[a.ID] == pins[b.ID] {
		t.Fatal("wrong initial work allocations", pins)
	}
	before, err := m.NativeState()
	must(t, err)
	must(t, m.Start(a.ID))
	must(t, m.Stop(a.ID))
	if !maps.Equal(m.PanelWorkAllocations(), pins) {
		t.Fatal("stop or start replaced an allocation")
	}
	must(t, m.Destroy(a.ID, true))
	kept := m.PanelWorkAllocations()
	if len(kept) != 1 || kept[b.ID] != pins[b.ID] {
		t.Fatal("retired area still offered", kept)
	}
	must(t, m.Destroy(a.ID, false))
	next := create(t, m, CreateRequest{User: a.User})
	fresh := m.PanelWorkAllocations()
	if next.ID != a.ID || fresh[a.ID] == 0 || fresh[a.ID] == pins[a.ID] || fresh[b.ID] != pins[b.ID] {
		t.Fatal("unexpected generation after replacement", pins, fresh)
	}
	after, err := m.NativeState()
	must(t, err)
	if !bytes.Equal(before, after) {
		t.Fatal("same visible state should not persist a generation")
	}
	clear(fresh)
	if len(m.PanelWorkAllocations()) != 2 {
		t.Fatal("caller changed manager state")
	}
}

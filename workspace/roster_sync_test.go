package workspace

import (
	"reflect"
	"testing"
)

func TestRosterSyncControlReceipt(t *testing.T) {
	m := New()
	work := lifecycleCreate(t, m, CreateRequest{}, false)
	comm := lifecycleCreate(t, m, CreateRequest{Role: Comm, Target: work}, true)
	for _, on := range []bool{false, true} {
		v, err := m.ApplyComponent(comm, "wxbridge", on, []byte(`{"fail":"sync-control"}`))
		if err == nil || !v.Written || v.Applied || !m.HasPendingComponents() || m.BridgeEnabled(comm) {
			t.Fatal(v, err)
		}
		if err := m.SetContactsJSON(comm, []byte(`{"contacts":[{"name":"主控"}]}`)); err != nil {
			t.Fatal(err)
		}
		before, _ := m.Get(comm)
		if before.State != "stopped" || before.Components["wxbridge"] != on || m.CompleteBridgeControl("ws99") ||
			m.CompleteBridgeControl(work) || !m.CompleteBridgeControl(comm) || m.CompleteBridgeControl(comm) {
			t.Fatal("completion must consume exactly one pending bridge sync")
		}
		after, _ := m.Get(comm)
		if !reflect.DeepEqual(before, after) || m.BridgeEnabled(comm) != on || m.HasPendingComponents() {
			t.Fatal("control sync changed the saved policy or lifecycle", before, after)
		}
	}
}

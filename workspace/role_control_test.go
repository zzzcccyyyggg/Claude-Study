package workspace

import (
	"bytes"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"
)

func TestCommRolePreparation(t *testing.T) {
	m, id := controlFixture(t)
	base := commRoleControl + id + "/"
	mode, _ := NativeMode("manual", 123)
	entries := map[string]ManagedEntry{
		commRoleLegacy: {Kind: "dir"}, base + "mode.json": {Kind: "file", Data: mode},
	}
	got, err := m.PrepareCommRole(id, entries, 1, false)
	if err != nil || got != (CommPreparation{UnitsChanged: true, ControlChanged: true, Reload: true}) {
		t.Fatal(got, err)
	}
	if entries[strings.TrimSuffix(commRoleControl, "/")].Mode != 0700 || entries[commRoleControl+id].Mode != 0755 || entries[base+"contacts.json"].Mode != 0644 || string(entries[base+"target-home"].Data) != "/home/labone\n" {
		t.Fatal(entries)
	}
	if err = m.SetComponent(id, "wxbridge", false); err != nil {
		t.Fatal(err)
	}
	got, err = m.PrepareCommRole(id, entries, 0, true)
	if err != nil || got != (CommPreparation{ControlChanged: true, LegacyRemoved: true}) || entries[base+"off"].Kind != "file" || len(entries[base+"off"].Data) != 0 {
		t.Fatal(got, err)
	}
	before := maps.Clone(entries)
	got, err = m.PrepareCommRole(id, entries, 0, true)
	if err != nil || got != (CommPreparation{}) || !reflect.DeepEqual(entries, before) {
		t.Fatal("not idempotent", got, err)
	}
	if err = m.SetComponent(id, "wxbridge", true); err != nil {
		t.Fatal(err)
	}
	if got, err = m.PrepareCommRole(id, entries, 0, false); err != nil || !got.ControlChanged || got.Reload || entries[base+"off"].Kind != "" || !bytes.Equal(entries[base+"mode.json"].Data, mode) {
		t.Fatal(got, err)
	}
}

func TestCommRoleFailureOrder(t *testing.T) {
	m, id := controlFixture(t)
	base := commRoleControl + id + "/"
	for _, tc := range []struct {
		name, key, step string
		cause           error
		reload          bool
	}{
		{"unit", commRolePlan(id)[1].name, "单元文件冲突", ErrUnitConflict, false},
		{"control", base + "target-home", "微信桥开关", ErrManagedIO, false},
		{"reload", "", "重载 systemd", ErrState, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries := map[string]ManagedEntry{commRoleLegacy: {Kind: "dir"}}
			if tc.key != "" {
				entries[tc.key] = ManagedEntry{Kind: "link"}
			}
			got, err := m.PrepareCommRole(id, entries, 0, true)
			var failure *SetupError
			if !errors.As(err, &failure) || failure.Code != 6 || failure.Step != tc.step || !errors.Is(err, tc.cause) || got.Reload != tc.reload || got.LegacyRemoved || !got.UnitsChanged {
				t.Fatal(got, err)
			}
			if entries[commRoleLegacy].Kind != "dir" || entries[commRolePlan(id)[0].name].Kind != "file" || (entries[base+"contacts.json"].Kind == "file") != tc.reload {
				t.Fatal("stages performed out of order")
			}
		})
	}
}

func TestCommRoleRefreshContacts(t *testing.T) {
	m, id := controlFixture(t)
	entries := map[string]ManagedEntry{}
	if changed, err := m.RefreshCommContacts(id, entries); changed || err != nil || len(entries) != 0 {
		t.Fatal("created missing controls")
	}
	if _, err := m.PrepareCommRole(id, entries, 0, false); err != nil {
		t.Fatal(err)
	}
	if changed, err := m.RefreshCommContacts(id, entries); changed || err != nil {
		t.Fatal(changed, err)
	}
	if _, err := m.LoadHostProfile([]byte("COMM=group\n")); err != nil {
		t.Fatal(err)
	}
	before := maps.Clone(entries)
	key := commRoleControl + id + "/contacts.json"
	if changed, err := m.RefreshCommContacts(id, entries); !changed || err != nil || string(entries[key].Data) != "{\"contacts\": [], \"private\": false}\n" {
		t.Fatal(changed, err, string(entries[key].Data))
	}
	before[key] = entries[key]
	if !reflect.DeepEqual(before, entries) {
		t.Fatal("refresh changed unrelated file")
	}
	entries[key] = ManagedEntry{Kind: "file", Data: entries[key].Data, Blocked: true}
	if changed, err := m.RefreshCommContacts(id, entries); err != nil || changed {
		t.Fatal("identical file should not require write")
	}
	if _, err := m.LoadHostProfile(nil); err != nil {
		t.Fatal(err)
	}
	if changed, err := m.RefreshCommContacts(id, entries); changed || !errors.Is(err, ErrManagedIO) {
		t.Fatal(changed, err)
	}
	delete(entries, key)
	if changed, err := m.RefreshCommContacts(id, entries); !changed || err != nil || !strings.Contains(string(entries[key].Data), "主控") {
		t.Fatal("lost saved roster")
	}
	entries[commRoleControl+id] = ManagedEntry{Kind: "link"}
	if changed, err := m.RefreshCommContacts(id, entries); changed || err != nil {
		t.Fatal("link followed")
	}
}

func TestCommRoleInvalidOwner(t *testing.T) {
	m, id := controlFixture(t)
	entries := map[string]ManagedEntry{}
	for _, bad := range []string{"ws01", "ws08", "../ws02"} {
		if _, err := m.PrepareCommRole(bad, entries, 0, false); err == nil || len(entries) != 0 {
			t.Fatal(bad, err)
		}
	}
	if _, err := m.PrepareCommRole(id, nil, 0, false); err == nil {
		t.Fatal("nil tree")
	}
	if _, err := m.PrepareCommRole(id, entries, -1, false); err == nil {
		t.Fatal("invalid count")
	}
	if changed, err := m.RefreshCommContacts("ws01", entries); changed || err != nil {
		t.Fatal(changed, err)
	}
}

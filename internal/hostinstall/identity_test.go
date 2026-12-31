package hostinstall

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"wscompute/workspace"
)

func TestIdentitiesWithGates(t *testing.T) {
	records := []workspace.Record{
		{ID: "ws08", Role: workspace.Work, State: "stopped", Components: map[string]bool{"files": false}},
		{ID: "ws03", Role: workspace.Work, State: "destroyed", HomeKept: true},
		{ID: "ws02", Role: workspace.Comm, State: "stopped", User: "peer_2", Target: "ws01", Xfer: &workspace.Xfer{}},
		{ID: "ws01", Role: workspace.Work, State: "running", User: "lab-1", Components: map[string]bool{"files": true}},
	}
	gates := []string{"ws08", "ws01"}
	ids, err := IdentitiesWithGates(records, gates)
	if err != nil {
		t.Fatal(err)
	}
	want := []Identity{
		{"lab-1", "ws01", "work", 1101, 1101, []int{}, "/home/lab-1"},
		{"ws01f", "ws01", "file", 2101, 2101, []int{}, "/var/lib/workspace-files/ws01"},
		{"ws01c", "ws01", "gate", 4101, 4101, []int{1101}, "/var/lib/workspace-compute/ws01"},
		{"peer_2", "ws02", "comm", 1102, 1102, []int{}, "/home/peer_2"},
		{"ws02f", "ws02", "file", 2102, 2102, []int{}, "/var/lib/workspace-files/ws02"},
		{"ws08", "ws08", "work", 1108, 1108, []int{}, "/home/ws08"},
		{"ws08c", "ws08", "gate", 4108, 4108, []int{1108}, "/var/lib/workspace-compute/ws08"},
	}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("identity layout = %+v", ids)
	}
	data, err := json.Marshal(ids[2])
	if err != nil || string(data) != `{"name":"ws01c","id":"ws01","role":"gate","uid":4101,"gid":4101,"groups":[1101],"home":"/var/lib/workspace-compute/ws01"}` {
		t.Fatalf("gate JSON = %s, %v", data, err)
	}
	if records[0].ID != "ws08" || records[0].User != "" || gates[0] != "ws08" {
		t.Fatal("input order or user changed")
	}
	slices.Reverse(records)
	slices.Reverse(gates)
	again, err := IdentitiesWithGates(records, gates)
	if err != nil || !reflect.DeepEqual(again, want) {
		t.Fatalf("reordered inputs = %+v, %v", again, err)
	}
	slices.Reverse(ids)
	passwd, group, err := AccountFiles(ids)
	if err != nil {
		t.Fatal(err)
	}
	const expectedPasswd = `root:!:0:0:root:/root:/bin/sh
lab-1:!:1101:1101:workspace-mgr ws01:/home/lab-1:/bin/bash
ws01f:!:2101:2101::/var/lib/workspace-files/ws01:/bin/bash
ws01c:!:4101:4101::/var/lib/workspace-compute/ws01:/bin/sh
peer_2:!:1102:1102:workspace-mgr ws02:/home/peer_2:/bin/bash
ws02f:!:2102:2102::/var/lib/workspace-files/ws02:/bin/bash
ws08:!:1108:1108:workspace-mgr ws08:/home/ws08:/bin/bash
ws08c:!:4108:4108::/var/lib/workspace-compute/ws08:/bin/sh
`
	const expectedGroup = `root:x:0:
wsmgr:x:6100:
lab-1:x:1101:ws01c
ws01f:x:2101:
ws01c:x:4101:
peer_2:x:1102:
ws02f:x:2102:
ws08:x:1108:ws08c
ws08c:x:4108:
`
	if string(passwd) != expectedPasswd || string(group) != expectedGroup || ids[0].Name != "ws08c" {
		t.Fatalf("unexpected passwd or group output\n%s\n%s", passwd, group)
	}
}

func TestIdentitiesEmptyAndDisabled(t *testing.T) {
	users, groups, err := AccountFiles(nil)
	if err != nil || string(users) != "root:!:0:0:root:/root:/bin/sh\n" || string(groups) != "root:x:0:\nwsmgr:x:6100:\n" {
		t.Fatal("empty layout lost the reserved entries")
	}
	records := []workspace.Record{
		{ID: "ws01", User: "ws01", Role: workspace.Work, State: "running"},
		{ID: "ws02", Role: workspace.Comm, State: "running", Target: "ws01", Components: map[string]bool{"files": false},
			Link: &workspace.Link{Enabled: true, Paired: true}, Xfer: &workspace.Xfer{Enabled: true, Keyed: true}},
	}
	ids, err := IdentitiesWithGates(records, nil)
	if err != nil || len(ids) != 3 || ids[1].Name != "ws01f" || ids[2].Name != "ws02" {
		t.Fatalf("file component or gateway selection = %+v, %v", ids, err)
	}
	_, groups, err = AccountFiles(ids)
	if err != nil || !bytes.Contains(groups, []byte("ws01:x:1101:\n")) {
		t.Fatal("no gateway should mean no extra members")
	}
}

func TestIdentitiesRejectConflicts(t *testing.T) {
	owner := workspace.Record{ID: "ws01", User: "owner", Role: workspace.Work, State: "running"}
	reject := func(records []workspace.Record, gates ...string) {
		t.Helper()
		if got, err := IdentitiesWithGates(records, gates); err == nil || got != nil {
			t.Fatalf("accepted %+v, gates %v", records, gates)
		}
	}
	for _, id := range []string{"", "ws00", "ws09", "ws1", "ws10", "ws001", "ws01\n", "../ws01"} {
		bad := owner
		bad.ID = id
		reject([]workspace.Record{bad})
	}
	for _, name := range []string{"root", "wsmgr", "sudo", "admin", "adm", "wheel", "nobody", "ws02", "ws01c", "ws08f", "ws02m", "ws04e", "a", "Bad", "aa:bb", "ab\ncd", "aa/bb", "abcdefghijklmnopq"} {
		bad := owner
		bad.User = name
		reject([]workspace.Record{bad})
	}
	for _, state := range []string{"", "allocating", "starting", "stopping", "failed", "destroying"} {
		bad := owner
		bad.State = state
		reject([]workspace.Record{bad})
	}
	for _, role := range []string{"", "file", "gate", "manager"} {
		bad := owner
		bad.Role = role
		reject([]workspace.Record{bad})
	}
	other := owner
	other.ID = "ws02"
	reject([]workspace.Record{owner, other})
	other.ID, other.User = owner.ID, "other"
	reject([]workspace.Record{owner, other})
	reject([]workspace.Record{owner}, owner.ID, owner.ID)
	reject([]workspace.Record{owner}, "ws02")
	other.ID, other.Role, other.Target = "ws02", workspace.Comm, owner.ID
	reject([]workspace.Record{owner, other}, other.ID)
	other.State = "destroyed"
	reject([]workspace.Record{owner, other}, other.ID)
}

func TestAccountFilesRejectAlteredIdentities(t *testing.T) {
	records := []workspace.Record{{ID: "ws01", Role: workspace.Work, State: "running"}}
	ids, err := IdentitiesWithGates(records, []string{"ws01"})
	if err != nil {
		t.Fatal(err)
	}
	reject := func(rows []Identity) {
		t.Helper()
		users, groups, err := AccountFiles(rows)
		if err == nil || users != nil || groups != nil {
			t.Fatalf("accepted %+v", rows)
		}
	}
	reject(ids[1:])
	reject(append(slices.Clone(ids), ids[1]))
	for _, mutate := range []func([]Identity){
		func(r []Identity) { r[0].UID = 0 },
		func(r []Identity) { r[0].GID = 6100 },
		func(r []Identity) { r[0].Name = "wsmgr" },
		func(r []Identity) { r[0].Role = workspace.Comm },
		func(r []Identity) { r[0].Groups = []int{0} },
		func(r []Identity) { r[1].Name = "fake:\nroot" },
		func(r []Identity) { r[1].Name = r[2].Name },
		func(r []Identity) { r[1].UID = r[0].UID },
		func(r []Identity) { r[1].Home = r[0].Home },
		func(r []Identity) { r[1].Groups = []int{1101} },
		func(r []Identity) { r[2].Groups = nil },
		func(r []Identity) { r[2].Groups = []int{1102} },
		func(r []Identity) { r[2].Groups = []int{1101, 6100} },
		func(r []Identity) { r[2].Home = "/root" },
		func(r []Identity) { r[2].ID = "ws08" },
		func(r []Identity) { r[2].Role = "root" },
	} {
		rows := slices.Clone(ids)
		mutate(rows)
		reject(rows)
	}
}

func TestIdentitiesAllSlots(t *testing.T) {
	var records []workspace.Record
	var gates []string
	for i := 8; i > 0; i-- {
		id := fmt.Sprintf("ws%02d", i)
		records = append(records, workspace.Record{ID: id, Role: workspace.Work, State: "stopped"})
		gates = append(gates, id)
	}
	ids, err := IdentitiesWithGates(records, gates)
	if err != nil || len(ids) != 24 {
		t.Fatalf("all slots: %d identities, %v", len(ids), err)
	}
	seen := map[int]bool{0: true, 6100: true}
	for _, row := range ids {
		if seen[row.UID] || row.UID != row.GID {
			t.Fatalf("numeric ID conflict: %+v", row)
		}
		seen[row.UID] = true
	}
	users, groups, err := AccountFiles(ids)
	if err != nil || bytes.Count(users, []byte("\n")) != 25 || bytes.Count(groups, []byte("\n")) != 26 {
		t.Fatal("incomplete account files")
	}
}

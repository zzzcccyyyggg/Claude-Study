package workspace

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestInventoryFixtureAndFirstSlot(t *testing.T) {
	s := InventorySnapshot{
		PortGroup: 1, CPUCores: 8,
		NetNS:          "aux (id: 2)\nws01\naux\nbad/name\nunused",
		Addresses:      "1: x inet 10.200.1.1/24\n2: y inet 192.0.2.10/24",
		Routes:         "10.200.200.0/24\n10.200.256.0/24",
		Links:          "1: veth-ws03@if42: test\n2: demo: flags",
		Listeners:      "LISTEN 0 1 [::]:7768\nLISTEN 0 1 *:7779\nLISTEN 0 1 127.0.0.1:7780\nincomplete",
		NSListeners:    map[string]string{"aux": "LISTEN 0 1 *:7769\nLISTEN 0 1 127.0.0.1:7769", "ghost": "LISTEN 0 1 *:7773"},
		Users:          "other\nws04:ignored\nws04\nws09",
		DirectoryUsers: "ws05",
		Declarations: []InventoryDeclaration{
			{Kind: "bin", Name: "planned", Text: "--port=7770"},
			{Kind: "unit", Name: "demo.service", Text: "10.200.5.2:7771"},
			{Kind: "sbin", Name: "other", Text: "127.0.0.1', 7771"},
			{Kind: "unit", Name: "skip.timer", Text: "--port=7773"},
			{Kind: "unit", Name: "ours.service", Text: "\n\n\n\n# managed-by: workspace-mgr\n--port 7773"},
			{Kind: "bin", Name: "skipped", NonRegular: true, Text: "--port=7773"},
		},
		Limits:  "RESERVED_PORTS=7772,7772\nMAX_RUNNING=4\nMAX_SHARED=0\nHOST_RESERVE_MB=1024",
		MemInfo: "MemTotal: 8388608 kB\nMemAvailable: 3146751 kB",
		Running: "ws07.service active\nws02.service active\nws09.service\n ws02.service",
	}
	records := []Record{{ID: "ws07", State: "failed", MemoryMB: 2048, Port: 7773}, {ID: "ws02", State: "running", Role: Comm, MemoryMB: 1024}}
	got, e := SummarizeInventory(s, records)
	must(t, e)
	want := InventoryOccupied{
		NetNS: []string{"aux", "unused", "ws01"}, Subnets: []int{1, 200}, DeclaredSubnets: []int{5},
		HostPorts: []int{7768, 7779}, NSPorts: map[string][]int{"aux": {7769}}, DeclaredPorts: []int{7770, 7771},
		DeclaredBy: []string{"/etc/systemd/system/demo.service", "/usr/local/sbin/other", "/usr/local/bin/planned"},
		Users:      []string{"ws04", "ws04"},
	}
	if !reflect.DeepEqual(got.Occupied, want) {
		t.Fatalf("%+v", got.Occupied)
	}
	if !slices.Equal(HostAddresses(s.Addresses), []string{"10.200.1.1", "192.0.2.10"}) || !slices.Equal(LinkNames(s.Links), []string{"demo", "veth-ws03"}) {
		t.Fatal("name parsing")
	}
	c := got.Capacity
	if c.Running != 1 || c.SharedRunning != 1 || *c.MaxRunning != 4 || *c.MaxShared != 0 || *c.MemCommittedMB != 2048 || *c.MemAvailableMB != 3072 || *c.MemAllocatableMB != 7168 || !slices.Equal(c.ReservedPorts, []int{7772}) {
		t.Fatalf("%+v", c)
	}
	if id, p, e := got.NextSlot(records); id != "ws08" || p != 7774 || e != nil {
		t.Fatal(id, p, e)
	}
	if _, _, e = got.NextSlot(append(records, Record{ID: "ws08", State: "destroyed", HomeKept: true})); e != ErrCapacity {
		t.Fatal("reused retained ID")
	}
	raw, e := json.Marshal(got)
	must(t, e)
	if strings.Contains(string(raw), "ignored") || strings.Contains(string(raw), "LISTEN") {
		t.Fatal("raw rows escaped into summary")
	}
}

func TestInventoryNullValuesAndErrors(t *testing.T) {
	r, e := SummarizeInventory(InventorySnapshot{}, nil)
	must(t, e)
	c := r.Capacity
	if c.CPUCores != nil || c.MemCommittedMB != nil || c.MaxRunning != nil || c.MemAvailableMB != nil || c.MemAllocatableMB != nil || *c.MaxShared != 1 || *c.MemReserveMB != 768 {
		t.Fatal(c)
	}
	if b, err := json.Marshal(r.Occupied); err != nil || strings.Contains(string(b), "null") {
		t.Fatal("empty summary must use arrays and object", string(b))
	}
	s := InventorySnapshot{Limits: "MAX_RUNNING=0\nMAX_SHARED=9\nHOST_RESERVE_MB=10\nHOST_RESERVE_MB=20\nRESERVED_PORTS=6768,6779", MemInfo: "MemTotal: 1111 kB"}
	r, e = SummarizeInventory(s, []Record{})
	must(t, e)
	c = r.Capacity
	if *c.MaxRunning != 0 || c.MaxShared != nil || c.MemReserveMB != nil || c.MemAllocatableMB != nil || *c.MemCommittedMB != 0 || len(c.ReservedPorts) != 0 {
		t.Fatal(c)
	}
	if _, _, e = r.NextSlot(nil); e != ErrInvalid {
		t.Fatal("malformed reservations allowed allocation")
	}
	s.Limits = "RESERVED_PORTS=6768,6769,6770,6771\nRESERVED_PORTS=6772,6773,6774,6775"
	r, e = SummarizeInventory(s, nil)
	must(t, e)
	if *r.Capacity.MemAllocatableMB != 0 {
		t.Fatal("negative capacity")
	}
	if _, _, e = r.NextSlot(nil); e != ErrCapacity {
		t.Fatal("management port became allocatable")
	}
	s.PortGroup = 4
	if _, e = SummarizeInventory(s, nil); e != ErrInvalid {
		t.Fatal(e)
	}
	if _, e = SummarizeInventory(InventorySnapshot{Declarations: []InventoryDeclaration{{Kind: "bin", Name: "../x", Text: "--port=6768"}}}, nil); e != ErrInvalid {
		t.Fatal("non-fixture path")
	}
}

func TestInventoryCommitmentAndLiveServices(t *testing.T) {
	records := []Record{{ID: "ws01", State: "starting"}, {ID: "ws02", State: "stopping", MemoryMB: 1024},
		{ID: "ws03", State: "failed", MemoryMB: 2048}, {ID: "ws04", State: "stopped", MemoryMB: 4096},
		{ID: "ws05", State: "running", Role: Comm, MemoryMB: 8192}, {ID: "ws06", State: "running", MemoryMB: 4096}}
	r, e := SummarizeInventory(InventorySnapshot{Running: "ws03.service\nws03.service\nws05.service\nws08.service\nws06-files.service"}, records)
	must(t, e)
	if c := r.Capacity; c.Running != 2 || c.SharedRunning != 1 || *c.MemCommittedMB != 10240 {
		t.Fatal(c)
	}
}

func TestInventoryManagerIsolation(t *testing.T) {
	m := NewWithLimits(Limits{PortGroup: 2, ReservedPorts: []int{8769}, UnavailableIDs: []string{"ws01"}})
	w := create(t, m, CreateRequest{})
	pair(t, m, w, "合成")
	r, e := m.HostInventory()
	must(t, e)
	if c := r.Capacity; c.Running != 1 || c.SharedRunning != 1 || *c.MemCommittedMB != w.MemoryMB || *c.CPUCores != 8 {
		t.Fatal(c)
	}
	id, port, e := r.NextSlot(m.List())
	must(t, e)
	r.Capacity.ReservedPorts[0] = 8768
	*r.Capacity.MaxRunning = 0
	again, e := m.HostInventory()
	must(t, e)
	if *again.Capacity.MaxRunning != 4 || again.Capacity.ReservedPorts[0] != 8769 {
		t.Fatal("aliased manager state")
	}
	other := create(t, m, CreateRequest{})
	if other.ID != id || other.Port != port {
		t.Fatal("preview diverged from lab assignment", id, port, other)
	}
	must(t, m.UpdateCapacity(0, 0, 0))
	again, e = m.HostInventory()
	must(t, e)
	if *again.Capacity.MaxRunning != 0 || *again.Capacity.MaxShared != 0 || *again.Capacity.MemAvailableMB != 0 {
		t.Fatal("zero limits replaced by defaults")
	}
}

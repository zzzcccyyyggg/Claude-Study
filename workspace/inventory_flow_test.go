package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func flowSource() InventorySource {
	return InventorySource{InventorySnapshot: InventorySnapshot{
		CPUCores: 4,
		MemInfo:  "MemTotal: 8388608 kB\nMemAvailable: 6291456 kB",
		Limits:   "HOST_RESERVE_MB=1024\nRESERVED_PORTS=6770",
		NetNS:    "ws03 (id: 1)", NSListeners: map[string]string{"ws03": "LISTEN 0 8 *:6771"},
		Declarations: []InventoryDeclaration{{Kind: "unit", Name: "demo.service", Text: "--port=6772"}},
	}}
}

func flowPair(s InventorySource) InventoryFlow {
	return InventoryFlow{Scans: []InventorySource{s, s}}
}

func TestInventoryFlowListenerRows(t *testing.T) {
	text := " LISTEN 0 1 127.0.0.1:6768 *:22  \r\nshort\nLISTEN 0 1 *:６７６９\u0085LISTEN 0 1 *:６７６９\n" +
		"L 0 1 [::]:0\nL 0 1 :::70000\nL 0 1 :1\nL 0 1 0.0.0.0:08\nL 0 1 x:+7\nL 0 1 x:-9\nL 0 1 443\nL 0 1 x:"
	rows := ParseInventoryListeners(text)
	if len(rows) != 7 || rows[0].Line != " LISTEN 0 1 127.0.0.1:6768 *:22  " || rows[1] != rows[2] {
		t.Fatal(rows)
	}
	for i, want := range []int{6768, 6769, 6769, 0, 70000, 1, 8} {
		if rows[i].Port != want || rows[i].Wildcard() != (i > 0) {
			t.Fatalf("row %d: %+v", i, rows[i])
		}
	}
	s := flowSource()
	s.Listeners = text
	report, err := New().CollectInventory(s)
	must(t, err)
	if !slices.Equal(report.Occupied.HostPorts, []int{6768, 6769}) {
		t.Fatal(report.Occupied)
	}
	legacy, err := SummarizeInventory(s.InventorySnapshot, nil)
	must(t, err)
	if !slices.Equal(legacy.Occupied.HostPorts, []int{6768}) {
		t.Fatal("flat historical snapshot changed")
	}
}

func TestInventoryFlowManagedFiles(t *testing.T) {
	rows := []ManagedEntry{
		{Name: "limits.conf", Kind: "file", Data: []byte("MAX_RUNNING=0\nMAX_SHARED=0\nRESERVED_PORTS=6768\nHOST_RESERVE_MB=0")},
		{Name: "users", Kind: "file", Data: []byte("ws02\nws02\nother")},
		{Name: "meminfo", Kind: "file", Data: []byte("MemTotal: 4194304 kB\nMemAvailable: 0 kB")},
		{Name: "unit", Kind: "dir"}, {Name: "sbin", Kind: "dir"}, {Name: "bin", Kind: "dir"},
		{Name: "unit/z.service", Kind: "file", Data: []byte("--port=6769")},
		{Name: "unit/a.service", Kind: "file", Data: []byte("10.200.2.0/24")},
		{Name: "unit/skip.timer", Kind: "file", Data: []byte("--port=6773")},
		{Name: "sbin/hidden", Kind: "file", Unreadable: true, Data: []byte("--port=6773")},
		{Name: "sbin/link", Kind: "link"},
		{Name: "sbin/cut", Kind: "file", Data: []byte(strings.Repeat(" ", ManagedReadLimit) + "--port=6773")},
		{Name: "sbin/manual", Kind: "file", Data: []byte("127.0.0.1', 6770")},
		{Name: "bin/own", Kind: "file", Data: []byte("x\u2028x\u0085x\r\nx\v" + inventoryMarker + "\n--port=6773")},
		{Name: "bin/legacy", Kind: "file", Data: []byte("\n\n\n\n\n" + inventoryMarker + "\n--port=6771")},
	}
	files, err := NewManagedFiles(rows)
	must(t, err)
	start := InventorySource{InventorySnapshot: InventorySnapshot{CPUCores: 3, NetNS: "ws01", DirectoryUsers: "ws04",
		Links: "2: veth-ws05@if4: flags", Routes: "10.200.5.0/24", Listeners: "LISTEN 0 8 [::]:6772"}}
	s, err := files.InventorySource(start)
	must(t, err)
	if _, err = files.InventorySource(s); !errors.Is(err, ErrInvalid) {
		t.Fatal("mixed directory and inline files")
	}
	m := New()
	report, err := m.CollectInventory(s)
	must(t, err)
	got := report.Occupied
	if !slices.Equal(got.Users, []string{"ws02", "ws02"}) || !slices.Equal(got.DeclaredPorts, []int{6769, 6770, 6771}) ||
		!slices.Equal(got.DeclaredBy, []string{"/etc/systemd/system/a.service", "/etc/systemd/system/z.service", "/usr/local/sbin/manual", "/usr/local/bin/legacy"}) {
		t.Fatal(got)
	}
	id, port, err := report.NextSlot(m.List())
	must(t, err)
	if id != "ws07" || port != 6773 || *report.Capacity.MemAllocatableMB != 4096 || *report.Capacity.MemAvailableMB != 0 {
		t.Fatal(id, port, report.Capacity)
	}
	// A running quota of zero or a low MemAvailable is not a create-time limit.
	work, err := m.CreateInventoryJSON([]byte(`{"cpus":3,"memoryMB":4096}`), flowPair(s))
	must(t, err)
	if work.ID != id || work.Port != port || work.State != "stopped" || work.CIDR != "10.200.6.0/24" {
		t.Fatal(work)
	}
	comm, err := m.AllocateInventoryJSON([]byte(`{"role":"comm","target":"ws07"}`), flowPair(s))
	must(t, err)
	if comm.ID != "ws08" || comm.Target != work.ID || comm.State != "allocating" || comm.Port != 6774 {
		t.Fatal(comm)
	}
	if _, err = m.AllocateInventoryJSON(nil, flowPair(s)); !errors.Is(err, ErrCapacity) {
		t.Fatal("reused occupied slot", err)
	}
	plain, err := m.Create(CreateRequest{})
	must(t, err)
	if plain.ID != "ws01" || plain.Port != 6768 {
		t.Fatal("observations leaked into manager limits", plain)
	}
}

func TestInventoryFlowHostStatus(t *testing.T) {
	m := New()
	work, err := m.Create(CreateRequest{})
	must(t, err)
	comm, err := m.Create(CreateRequest{Role: Comm, Target: work.ID})
	must(t, err)
	s := flowSource()
	s.Running = "ws01.service\nws01.service\nws02.service\nws07.service"
	s.Limits += "\nCOMM=private\nMAX_RUNNING=3\nMAX_SHARED=1"
	s.ExitCodes = map[string]int{"running": 1, "ns:inactive": 124}
	full := ReadyHostStatusSnapshot()
	full.Inventory = &s
	report, err := SummarizeHostStatus(full, m.List())
	must(t, err)
	main, err := m.CollectInventory(s)
	must(t, err)
	if !reflect.DeepEqual(report.InventoryReport, main) || !report.Prepared || !report.Features.Private || report.Features.Group ||
		report.Capacity.Running != 2 || report.Capacity.SharedRunning != 1 || *report.Capacity.MemCommittedMB != work.MemoryMB ||
		*report.Capacity.MemAllocatableMB != 7168 || *report.Capacity.MemAvailableMB != 6144 {
		t.Fatal(report, comm.ID)
	}
	full.StoreError = true
	noStore, err := SummarizeHostStatus(full, m.List())
	must(t, err)
	if noStore.Capacity.MemCommittedMB != nil || noStore.Capacity.Running != 3 || noStore.Capacity.SharedRunning != 0 {
		t.Fatal(noStore.Capacity)
	}
	full.Limits = "MAX_RUNNING=1"
	if _, err = SummarizeHostStatus(full, m.List()); !errors.Is(err, ErrInvalid) {
		t.Fatal("conflicting source accepted")
	}
	next, err := m.AllocateInventoryJSON(nil, flowPair(s))
	must(t, err)
	if next.ID != "ws04" || next.Port != 6773 || next.CIDR != "10.200.3.0/24" {
		t.Fatal(next)
	}
}

func checkFlowFailure(t *testing.T, m *Manager, raw string, flow InventoryFlow, code int, step string) {
	t.Helper()
	before, n := m.List(), m.sequence
	got, err := m.AllocateInventoryJSON([]byte(raw), flow)
	var failure *AllocationError
	if code == 0 && !errors.Is(err, ErrInvalid) || code != 0 && (!errors.As(err, &failure) || failure.Code != code || failure.Step != step) ||
		got.ID != "" || m.sequence != n || !reflect.DeepEqual(before, m.List()) {
		t.Fatalf("want %d %s, got %+v %v", code, step, got, err)
	}
}

func TestInventoryFlowProbeFailures(t *testing.T) {
	m := New()
	for _, field := range []string{"netns", "links", "addresses", "routes", "listeners", "ns:ws03", "directoryUsers"} {
		s := flowSource()
		s.ExitCodes = map[string]int{field: 124}
		report, err := m.CollectInventory(s)
		must(t, err)
		if !slices.Equal(report.Occupied.NSPorts["ws03"], []int{6771}) {
			t.Fatal("read-only collection lost stdout", field)
		}
		if _, _, e := report.NextSlot(nil); !errors.Is(e, ErrState) {
			t.Fatal("unsafe preview", field)
		}
		for i := range 2 {
			flow := flowPair(flowSource())
			flow.Scans[i] = s
			checkFlowFailure(t, m, "{}", flow, 6, "清点资源")
		}
	}
	flow := flowPair(flowSource())
	flow.Scans[1].Links = "1: veth-ws01@if4:"
	checkFlowFailure(t, m, "{}", flow, 4, "分配")
	flow.Scans[1].Links = "2: unrelated@if5:"
	flow.Scans[0].Limits += "\nRESERVED_PORTS=6776"
	flow.Scans[1].ExitCodes = map[string]int{"addresses": 1}
	checkFlowFailure(t, m, "{}", flow, 3, "整机准备")
	flow.Scans[0].Limits = ""
	flow.Scans[0].Users = "ws01\nws02\nws03\nws04\nws05\nws06\nws07\nws08"
	checkFlowFailure(t, m, "{}", flow, 6, "清点资源")
}

func TestInventoryFlowRequestPriority(t *testing.T) {
	m := New()
	for _, raw := range []string{`{"cpus":0}`, `{"cpus":1,"cpus":2}`, `{"cpus":null}`, `{"cpus":1.0}`, `{"unknown":1}`, `{"role":"comm"}`, `{"role":"work","contact":"x"}`} {
		checkFlowFailure(t, m, raw, flowPair(InventorySource{}), 2, "参数校验")
	}
	for i := range 5 {
		s := flowSource()
		s.ExitCodes = map[string]int{"listeners": 1}
		switch i {
		case 0:
			s.CPUCores = 0
		case 1:
			s.CPUCores = 1
		case 2:
			s.MemInfo = ""
		case 3:
			s.Limits += "\nHOST_RESERVE_MB=2048"
		case 4:
			s.MemInfo = "MemTotal: 4194303 kB"
		}
		checkFlowFailure(t, m, "{}", flowPair(s), 3, "资源检查")
	}
	s := flowSource()
	flow := flowPair(s)
	flow.DefaultWasSet = true
	user := `{"user":"demo"}`
	checkFlowFailure(t, m, user, flow, 6, "分配")
	flow.UserLookup = []int{2, 0}
	checkFlowFailure(t, m, user, flow, 3, "分配")
	flow.UserLookup = []int{2, 2}
	work, err := m.CreateInventoryJSON([]byte(user), flow)
	must(t, err)
	if !work.EgressPending || work.ID != "ws01" {
		t.Fatal(work)
	}
	checkFlowFailure(t, m, user, flow, 3, "分配")
	for _, limits := range []string{"COMM=off", "COMM=bad"} {
		s.Limits = limits
		checkFlowFailure(t, m, `{"role":"comm","target":"ws01"}`, flowPair(s), 3, "分配")
	}
	m.SetFeatures(Features{})
	checkFlowFailure(t, m, `{"role":"comm","target":"ws01"}`, flow, 3, "分配")
	checkFlowFailure(t, m, `{"cpus":9}`, flowPair(InventorySource{InventorySnapshot: InventorySnapshot{CPUCores: 10, MemInfo: s.MemInfo}}), 3, "资源检查")
}

func TestInventoryFlowShapeAndGroups(t *testing.T) {
	for group := range 4 {
		base := 6768 + group*1000
		m := NewWithLimits(Limits{PortGroup: group, ReservedPorts: []int{base}, UnavailableIDs: []string{"ws01"}})
		s := flowSource()
		s.PortGroup = group
		s.Limits = fmt.Sprintf("RESERVED_PORTS=%d", base+1)
		s.NSListeners = nil
		s.Declarations = nil
		r, err := m.CollectInventory(s)
		must(t, err)
		id, p, err := r.NextSlot(m.List())
		must(t, err)
		got, err := m.AllocateInventoryJSON(nil, flowPair(s))
		must(t, err)
		if id != "ws02" || p != base+2 || id != got.ID || p != got.Port {
			t.Fatal(id, p, got)
		}
	}
	m := New()
	checkFlowFailure(t, m, "", InventoryFlow{Scans: []InventorySource{flowSource()}}, 0, "")
	flow := flowPair(flowSource())
	flow.Scans = append(flow.Scans, flowSource())
	checkFlowFailure(t, m, "", flow, 0, "")
	for _, raw := range []string{`{"scans":[{},null]}`, `{"scans":[{},{"execute":"x"}]}`} {
		if json.Unmarshal([]byte(raw), &flow) == nil {
			t.Fatal("malformed scan", raw)
		}
	}
	for i := range 5 {
		s := flowSource()
		switch i {
		case 0:
			s.ExitCodes = map[string]int{"listener": 1}
		case 1:
			s.ExitCodes = map[string]int{"ns:../x": 1}
		case 2:
			s.Declarations[0].Name = "../x"
		case 3:
			s.Declarations = append(s.Declarations, s.Declarations[0])
		case 4:
			s.PortGroup = 2
		}
		checkFlowFailure(t, m, "", flowPair(s), 0, "")
	}
}

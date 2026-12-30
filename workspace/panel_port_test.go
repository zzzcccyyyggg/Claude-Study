package workspace

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func checkPanelPort(t *testing.T, body string, group int, records []Record, report InventoryReport, want int) {
	t.Helper()
	plan, err := PlanPanelPort("ws02", json.RawMessage(body), group, records, report)
	expected := []PanelStep{{Argv: []string{"set-port", "ws02", strconv.Itoa(want)}}}
	if err != nil || !reflect.DeepEqual(plan, expected) {
		t.Fatalf("group %d body %q: got %v, %v, want %v", group, body, plan, err, expected)
	}
}

func TestPanelPortAutomatic(t *testing.T) {
	for group := range 4 {
		first := 6768 + 1000*group
		records := []Record{
			{ID: "ws01", Port: first + 1, State: "stopped"},
			{ID: "ws02", Port: first, Role: Comm},
		}
		snapshot := InventorySnapshot{
			PortGroup: group,
			Limits:    fmt.Sprintf("RESERVED_PORTS=%d", first+2),
			Listeners: fmt.Sprintf("LISTEN 0 10 [::]:%d", first+3),
			Declarations: []InventoryDeclaration{
				{Kind: "bin", Name: "fixture", Text: fmt.Sprintf("--port=%d", first+4)},
			},
			NetNS: "one\ntwo",
			NSListeners: map[string]string{
				"one": fmt.Sprintf("LISTEN 0 10 *:%d", first+5),
				"two": fmt.Sprintf("LISTEN 0 10 *:%d", first+6),
			},
		}
		report, err := SummarizeInventory(snapshot, records)
		if err != nil {
			t.Fatal(err)
		}
		for _, body := range []string{"", " null\n", "{}", `{"Port":null,"extra":[123]}`} {
			checkPanelPort(t, body, group, records, report, first+7)
		}
		report.Occupied.HostPorts = append(report.Occupied.HostPorts, first+7)
		if plan, err := PlanPanelPort("ws02", nil, group, records, report); err != ErrCapacity || plan != nil {
			t.Fatalf("group %d exhausted: %v %v", group, plan, err)
		}
		// Even a fully occupied group accepts an explicit request for planning.
		checkPanelPort(t, fmt.Sprintf(`{"port":%d}`, first+7), group, records, report, first+7)
	}
}

func TestPanelPortFirstAvailable(t *testing.T) {
	records := []Record{{ID: "ws02", Port: 6775}}
	report, err := SummarizeInventory(InventorySnapshot{}, records)
	if err != nil {
		t.Fatal(err)
	}
	report.Occupied.NSPorts["empty"] = []int{}
	report.Occupied.HostPorts = []int{6769, 6769, 6779, 7768}
	checkPanelPort(t, "null", 0, records, report, 6768)
	// A workspace still in the previous group need not keep its old index.
	records[0].Port = 7774
	report.Capacity.ReservedPorts = []int{6768}
	checkPanelPort(t, "{}", 0, records, report, 6770)
}

func TestPanelPortManual(t *testing.T) {
	records := []Record{{ID: "ws02", Port: 6768}, {ID: "ws03", Port: 6769}}
	for body, port := range map[string]int{
		`{"port":"6768"}`: 6768, `{"port":6769}`: 6769,
		`{"port":6.775e3,"x":true}`: 6775, `{"port":6770.0}`: 6770,
	} {
		checkPanelPort(t, body, 0, records, InventoryReport{}, port)
	}
	checkPanelPort(t, `{"port":"9775"}`, 3, records, InventoryReport{}, 9775)
}

func TestPanelPortInvalid(t *testing.T) {
	records := []Record{{ID: "ws02", Port: 6768}}
	reject := func(id, body string, group int, want error) {
		t.Helper()
		plan, err := PlanPanelPort(id, json.RawMessage(body), group, records, InventoryReport{})
		if plan != nil || err != want {
			t.Fatalf("id %q group %d body %.60q: %v %v, want %v", id, group, body, plan, err, want)
		}
	}
	for _, id := range []string{"ws00", "ws09", "ws2", "WS02", "/api/workspaces/ws02/port"} {
		reject(id, "{}", 0, ErrInvalid)
	}
	reject("ws08", "null", 0, ErrNotFound)
	reject("ws08", "[]", 0, ErrNotFound)
	reject("ws02", "{}", -1, ErrInvalid)
	reject("ws02", `{"port":6769}`, 4, ErrInvalid)
	for _, body := range []string{
		"[]", "false", "123", `"6768"`, `{"port":null}`, `{"port":false}`,
		`{"port":[]}`, `{"port":{}}`, `{"port":6770.5}`, `{"port":"06768"}`,
		`{"port":" 6768"}`, `{"port":"6.768e3"}`, `{"port":6779}`, `{"port":7768}`,
		`{"port":6768,"p\u006frt":6769}`, `{"port":6769`, "{}null",
		"{\"x\":\"\xff\"}", strings.Repeat(" ", 4096) + "{}",
	} {
		reject("ws02", body, 0, ErrInvalid)
	}
}

func TestPanelPortObservation(t *testing.T) {
	records := []Record{{ID: "ws02", Port: 6768}}
	for _, breakReport := range []func(*InventoryReport){
		func(r *InventoryReport) { r.Capacity.ReservedPorts = nil },
		func(r *InventoryReport) { r.Occupied.HostPorts = nil },
		func(r *InventoryReport) { r.Occupied.DeclaredPorts = nil },
		func(r *InventoryReport) { r.Occupied.NSPorts = nil },
		func(r *InventoryReport) { r.Occupied.NSPorts["missing"] = nil },
		func(r *InventoryReport) { r.invalidPorts = true },
	} {
		r, err := SummarizeInventory(InventorySnapshot{}, records)
		if err != nil {
			t.Fatal(err)
		}
		breakReport(&r)
		if plan, err := PlanPanelPort("ws02", nil, 0, records, r); plan != nil || err != ErrPortObservation {
			t.Fatalf("incomplete report: %v %v", plan, err)
		}
		checkPanelPort(t, `{"port":6769}`, 0, records, r, 6769)
	}
}

func TestPanelPortLegacyPlan(t *testing.T) {
	const path = "/api/workspaces/ws02/port"
	for _, raw := range []string{"", "null", "{}", `{"x":true}`} {
		if plan, err := PlanPanel("POST", path, json.RawMessage(raw)); plan != nil || err != ErrInvalid {
			t.Fatalf("legacy automatic: %v %v", plan, err)
		}
	}
	plan, err := PlanPanel("POST", path, json.RawMessage(`{"port":9.775e3}`))
	if err != nil || !reflect.DeepEqual(plan, []PanelStep{{Argv: []string{"set-port", "ws02", "9775"}}}) {
		t.Fatalf("legacy explicit: %v %v", plan, err)
	}
}

func TestPanelPortObservationOrder(t *testing.T) {
	calls := 0
	inventory := func() (InventoryReport, error) {
		calls++
		return InventoryReport{}, ErrState
	}
	records := []Record{{ID: "ws01", Port: 6768}}
	if _, e := planPanelPort("ws02", []byte("[]"), 0, records, inventory); e != ErrNotFound {
		t.Fatal(e)
	}
	if _, e := planPanelPort("ws01", []byte("true"), 0, records, inventory); e != ErrInvalid {
		t.Fatal(e)
	}
	if _, e := planPanelPort("ws01", []byte(`{"port":6769}`), 0, records, inventory); e != nil || calls != 0 {
		t.Fatal(e, calls)
	}
	if _, e := planPanelPort("ws01", nil, 0, records, inventory); e != ErrPortUnavailable || calls != 1 {
		t.Fatal(e, calls)
	}
}

// The planner accepts typed records. Reject a damaged source at the load
// boundary, before a JSON null could silently become a free port zero.
func TestPanelPortInvalidStoredPort(t *testing.T) {
	for _, id := range []string{"ws07", "ws08"} {
		for _, v := range []any{nil, "7774", 0, true, 7774.5} {
			rows := nativeFixture()
			rows[id]["port"] = v
			if m, err := LoadNativeState(nativeInput(t, rows)); err == nil || m != nil {
				t.Fatalf("loaded invalid port for %s: %v", id, v)
			}
		}
	}
}

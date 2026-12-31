package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func openPortFixtureUnit(t *testing.T, m *Manager, target string) string {
	t.Helper()
	var q CreateRequest
	if target != "" {
		q.Role = Comm
		q.Target = target
	}
	r, err := m.Create(q)
	if err != nil {
		t.Fatal(err)
	}
	return r.ID
}
func requireOpenError(t *testing.T, err error, code int) {
	t.Helper()
	var got *OpenPortError
	if !errors.As(err, &got) || got.Code != code || got.Step == "" || got.Message == "" {
		t.Fatalf("expected open port error %d; got %v", code, err)
	}
}

func TestOpenPortsRequest(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"ports":null}`, `{"ports":"1024"}`, `{"ports":[true]}`, `{"ports":[null]}`, `{"ports":[8080.0]}`,
		`{"ports":[8e3]}`, `{"ports":[2000,1999]}`, `{"ports":[2000,2000]}`, `{"ports":[1,2,3,4,5]}`,
		`{"ports":[],"names":null}`, `{"ports":[],"other":1}`, `{"ports":[1024],"names":{"01024":"A"}}`,
		`{"ports":[1024],"names":{"1024":1}}`, `{"ports":[1024],"names":{"1024":"试验."}}`,
		`{"ports":[1024],"names":{"1024":" 1"}}`, `{"ports":[1024],"names":{"1024":"."}}`,
		`{"ports":[1024],"target":"test"}`, `{"ports":[]}{}`,
	} {
		if ValidateOpenPortsJSON([]byte(raw)) {
			t.Fatal(raw)
		}
		_, err := ParseOpenPorts([]byte(raw))
		requireOpenError(t, err, 3)
	}
	for _, raw := range []string{`{"ports":[]}`, `{"ports":[1,2]}`, `{"ports":[1024,2048,8192,65535],"names":{"65535":"数据 1","1024":"A_B-2.X"}}`} {
		if !ValidateOpenPortsJSON([]byte(raw)) {
			t.Fatal(raw)
		}
	}
	raw := fmt.Sprintf("%-1024s", `{"ports":[]}`)
	if !ValidateOpenPortsJSON([]byte(raw)) || ValidateOpenPortsJSON([]byte(raw+" ")) {
		t.Fatal("request byte boundary")
	}
	if !ValidOpenPortName(strings.Repeat("字", 16)) || ValidOpenPortName(strings.Repeat("字", 17)) {
		t.Fatal("name length")
	}
}

func TestOpenPortLifecycleAndOwnership(t *testing.T) {
	m := New()
	w := openPortFixtureUnit(t, m, "")
	c := openPortFixtureUnit(t, m, w)
	raw := []byte(`{"ports":[8123,18765],"names":{"8123":"示例 API"}}`)
	first, err := m.SetOpenPortsJSON(w, raw)
	if err != nil || first.OpenPorts[0].State != "stopped" {
		t.Fatal(first, err)
	}
	first.OpenPortNames["8123"] = "已改"
	first.OpenPorts[0].State = "changed"
	if _, err = m.SetOpenPortsJSON(c, raw); err == nil || !strings.Contains(err.Error(), w) {
		t.Fatal("shared number", err)
	}
	for _, op := range []struct {
		run   func(string) error
		state string
	}{
		{m.Start, "listening"}, {m.Stop, "stopped"}, {m.Fail, "stopped"}, {m.Start, "listening"},
	} {
		if err = op.run(w); err != nil {
			t.Fatal(err)
		}
		s, err := m.OpenPortStatus(w)
		if err != nil || s.OpenPortNames["8123"] != "示例 API" || len(s.OpenPorts) != 2 || s.OpenPorts[0].State != op.state {
			t.Fatal(s, err)
		}
	}
	if _, err = m.SetOpenPortsJSON(c, []byte(`{"ports":[8124]}`)); err != nil {
		t.Fatal(err)
	}
	list := m.OpenPortsList()
	if len(list.Workspaces) != 2 || list.Workspaces[0].ID != w || list.Workspaces[0].Port != 6768 || list.Workspaces[1].ID != c {
		t.Fatal(list)
	}
	list.Workspaces[0].OpenPorts[0].Port = 0
	if m.OpenPortsList().Workspaces[0].OpenPorts[0].Port != 8123 {
		t.Fatal("mutable list")
	}
	if err = m.Destroy(w, true); err != nil {
		t.Fatal(err)
	}
	retired, err := m.OpenPortStatus(w)
	if err != nil || len(retired.OpenPortNames) != 0 || len(retired.OpenPorts) != 0 || len(m.OpenPortsList().Workspaces) != 1 {
		t.Fatal(retired, err)
	}
	_, err = m.SetOpenPortsJSON(w, raw)
	requireOpenError(t, err, 3)
	if _, err = m.SetOpenPortsJSON(c, raw); err != nil {
		t.Fatal("retained home blocked reservation", err)
	}
	if err = m.Destroy(w, false); err != nil {
		t.Fatal(err)
	}
	_, err = m.SetOpenPortsJSON(w, raw)
	requireOpenError(t, err, 7)
	if next := openPortFixtureUnit(t, m, ""); next != w {
		t.Fatal(next)
	}
	empty, _ := m.OpenPortStatus(w)
	if empty.OpenPortNames == nil || empty.OpenPorts == nil || len(empty.OpenPorts) > 0 {
		t.Fatal(empty)
	}
	if _, err = m.SetOpenPortsJSON(c, []byte(`{"ports":[]}`)); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(m.OpenPortsList())
	if string(encoded) != `{"workspaces":[]}` {
		t.Fatal(string(encoded))
	}
}

func TestOpenPortHostQuota(t *testing.T) {
	m := New()
	var ids []string
	for i := 0; i < 5; i++ {
		id := openPortFixtureUnit(t, m, "")
		ids = append(ids, id)
		p := 8100 + 4*i
		req := fmt.Sprintf(`{"ports":[%d,%d,%d,%d]}`, p, p+1, p+2, p+3)
		_, err := m.SetOpenPortsJSON(id, []byte(req))
		if i == 4 {
			requireOpenError(t, err, 3)
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.SetOpenPortsJSON(ids[0], []byte(`{"ports":[8300,8301,8302,8303]}`)); err != nil {
		t.Fatal("replacement counted twice", err)
	}
	if _, err := m.SetOpenPortsJSON(ids[1], []byte(`{"ports":[]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetOpenPortsJSON(ids[4], []byte(`{"ports":[8304]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestOpenPortConflictRollback(t *testing.T) {
	m := New()
	rec, err := m.Allocate(CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	id := rec.ID
	raw := []byte(`{"ports":[8100],"names":{"8100":"原名称"}}`)
	_, err = m.SetOpenPortsJSON(id, raw)
	requireOpenError(t, err, 3)
	if err = m.Provision(id); err != nil {
		t.Fatal(err)
	}
	original, err := m.SetOpenPortsJSON(id, raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q    OpenPortFixture
		code int
	}{
		{OpenPortFixture{Occupied: []int{8101}}, 3},
		{OpenPortFixture{SSHPort: 8100}, 3},
		{OpenPortFixture{ScanFailed: true}, 6},
		{OpenPortFixture{UnitConflict: true}, 6},
		{OpenPortFixture{RevokeFailed: true}, 6},
		{OpenPortFixture{ReconcileFailed: true}, 6},
	} {
		body := []byte(`{"ports":[8100,8101],"names":{"8100":"变化"}}`)
		if tc.q.RevokeFailed {
			body = []byte(`{"ports":[8101],"names":{"8101":"变化"}}`)
		}
		_, err = m.SetOpenPortsWithFixture(id, body, tc.q)
		requireOpenError(t, err, tc.code)
		s, err := m.OpenPortStatus(id)
		if err != nil || !reflect.DeepEqual(s, original) {
			t.Fatal(s, err)
		}
	}
	if _, err = m.SetOpenPortsWithFixture(id, raw, OpenPortFixture{Occupied: []int{8100}, ScanFailed: true}); err != nil {
		t.Fatal("rechecked retained number", err)
	}
	// A replacement that retains every old port has no revocation step and
	// can still update its aliases while the synthetic cleanup is unavailable.
	if _, err = m.SetOpenPortsWithFixture(id, []byte(`{"ports":[8100],"names":{"8100":"新名称"}}`), OpenPortFixture{RevokeFailed: true}); err != nil {
		t.Fatal("alias-only update should not revoke", err)
	}
	if got, err := m.OpenPortStatus(id); err != nil || got.OpenPortNames["8100"] != "新名称" {
		t.Fatal(got, err)
	}
	for _, p := range []int{0, 22, 1023, 1719, 2222, 5901, 6768, 7768, 8768, 9768, 10899, 15001, 26775, 33890, 35999, 65536} {
		_, err = m.SetOpenPortsJSON(id, []byte(fmt.Sprintf(`{"ports":[%d]}`, p)))
		requireOpenError(t, err, 3)
	}
}

func TestOpenPortObservationRetry(t *testing.T) {
	m := New()
	id := openPortFixtureUnit(t, m, "")
	if err := m.Start(id); err != nil {
		t.Fatal(err)
	}
	good := OpenPortObservation{"active", "running", 42, []OpenPortListener{{"127.0.0.1", []int{42}}}}
	conflict := OpenPortObservation{"active", "running", 42, []OpenPortListener{{"127.0.0.1", []int{42, 43}}}}
	failed := OpenPortObservation{ActiveState: "failed"}
	raw := []byte(`{"ports":[8100]}`)
	for _, tc := range []struct {
		samples []OpenPortObservation
		want    string
	}{
		{[]OpenPortObservation{{}, good}, "listening"},
		{[]OpenPortObservation{conflict, good}, "conflict"},
		{[]OpenPortObservation{failed, good}, "failed"},
		{[]OpenPortObservation{{}, {}, {}, {}, {}, good}, "listening"},
		{[]OpenPortObservation{{}, {}, {}, {}, {}, {}, good}, "stopped"},
	} {
		q := OpenPortFixture{}
		for _, s := range tc.samples {
			q.Frames = append(q.Frames, map[int]OpenPortObservation{8100: s})
		}
		r, err := m.SetOpenPortsWithFixture(id, raw, q)
		if err != nil || r.OpenPorts[0].State != tc.want || m.OpenPortsList().Workspaces[0].OpenPorts[0].State != tc.want {
			t.Fatal(r, err)
		}
	}
	if err := m.Stop(id); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(id); err != nil {
		t.Fatal(err)
	}
	if got := m.OpenPortsList().Workspaces[0].OpenPorts[0].State; got != "listening" {
		t.Fatal(got)
	}
}

func TestOpenPortConcurrentClaim(t *testing.T) {
	m := New()
	var wg sync.WaitGroup
	for range 8 {
		id := openPortFixtureUnit(t, m, "")
		wg.Go(func() {
			_, err := m.SetOpenPortsJSON(id, []byte(`{"ports":[8123]}`))
			if err != nil && !errors.Is(err, ErrDenied) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if rows := m.OpenPortsList().Workspaces; len(rows) != 1 {
		t.Fatal(rows)
	}
}

package workspace

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

func portError(t *testing.T, e error, code int, step string) {
	t.Helper()
	var se *SetupError
	if !errors.As(e, &se) || se.Code != code || se.Step != step {
		t.Fatalf("%#v, want %d %s", e, code, step)
	}
}

func TestPortGroupMoveAndChannels(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{CPUs: 3, MemoryMB: 3584, User: "example"})
	c := pair(t, m, w, "样本")
	must(t, m.SetFileLink(c.ID, Xfer{Enabled: true}))
	must(t, m.SetFileLink(c.ID, Xfer{Enabled: true, Keyed: true}))
	_, e := m.SetPortObserved(c.ID, 6775, nil)
	must(t, e)
	must(t, m.Authorize(c.ID, w.ID))
	change, e := m.MigratePortGroup([]byte(`{"portGroup":1,"reservedPorts":[7768],"occupiedPorts":[7769]}`))
	must(t, e)
	if !change.Changed || !slices.Equal(change.Moved, []PortMove{{"ws01", 6768, 7770}, {"ws02", 6775, 7775}}) {
		t.Fatal(change)
	}
	after, _ := m.Get(w.ID)
	if after.CPUs != 3 || after.MemoryMB != 3584 || after.User != w.User || after.State != "running" {
		t.Fatal(after)
	}
	if m.Authorize(c.ID, w.ID) == nil {
		t.Fatal("paired after target address change")
	}
	must(t, m.AuthorizeFiles(c.ID, w.ID))
	must(t, m.Pair(c.ID))
	change, e = m.MigratePortGroup(nil)
	must(t, e)
	if change.Changed || change.Moved == nil || len(change.Moved) != 0 {
		t.Fatal(change)
	}
	must(t, m.Authorize(c.ID, w.ID))
	next := create(t, m, CreateRequest{})
	if next.Port != 7769 {
		t.Fatal(next)
	}
	inv, e := m.HostInventory()
	must(t, e)
	_, p, e := inv.NextSlot(m.List())
	must(t, e)
	if p != 7771 {
		t.Fatal(p)
	}
}

func TestPortGroupPreflightAndFailure(t *testing.T) {
	m := New()
	a := create(t, m, CreateRequest{})
	b, e := m.Allocate(CreateRequest{})
	must(t, e)
	out, e := m.MigratePortGroup([]byte(`{"portGroup":3}`))
	portError(t, e, 3, "状态")
	if !out.Changed || m.PortGroup() != 3 || m.List()[0].Port != a.Port {
		t.Fatal(out)
	}
	must(t, m.Provision(b.ID))
	must(t, m.Start(b.ID))
	out, e = m.MigratePortGroup([]byte(`{"failID":"ws02","failStep":"生成单元"}`))
	portError(t, e, 6, "生成单元")
	view, e := m.SetupStatus(b.ID)
	must(t, e)
	if !out.Changed || len(out.Moved) != 1 || m.List()[0].Port != 9768 || view.Port != 9769 || view.State != "failed" || view.FailedStep == nil || *view.FailedStep != "生成单元" {
		t.Fatal(out, view)
	}
	out, e = m.MigratePortGroup(nil)
	must(t, e)
	if out.Changed || m.List()[1].State != "failed" {
		t.Fatal(out)
	}
	rec, e := m.SetPortObserved(b.ID, 9769, nil)
	must(t, e)
	if rec.State != "stopped" || !rec.Changed {
		t.Fatal(rec)
	}
	h := m.History(b.ID)
	if !slices.Equal(h[len(h)-4:], []string{"starting", "failed", "stopping", "stopped"}) {
		t.Fatal(h)
	}
}

func TestPortGroupAdmission(t *testing.T) {
	m := New()
	a := create(t, m, CreateRequest{})
	b := create(t, m, CreateRequest{})
	must(t, m.Destroy(b.ID, true))
	for _, raw := range []string{`{"portGroup":null}`, `{"portGroup":4}`, `{"portGroup":true}`, `{"portGroup":0.0}`, `{"portGroup":-1}`, `{"portGroup":"1"}`, `[]`} {
		out, e := m.MigratePortGroup([]byte(raw))
		portError(t, e, 3, "端口组")
		if out.Changed {
			t.Fatal(out)
		}
	}
	for _, raw := range []string{`{"failStep":"bad"}`, `{"occupiedPorts":[0]}`, `{"failID":"ws09","failStep":"端口"}`, `{"portGroup":1,"portGroup":2}`, `{"extra":true}`} {
		if _, e := m.MigratePortGroup([]byte(raw)); !errors.Is(e, ErrInvalid) {
			t.Fatal(raw, e)
		}
	}
	for _, v := range []struct {
		port int
		raw  string
	}{{a.Port, ""}, {b.Port, ""}, {6775, `{"occupiedPorts":[6775]}`}, {7769, ""}} {
		r, e := m.SetPortObserved(a.ID, v.port, []byte(v.raw))
		portError(t, e, 3, "端口")
		if r.Changed || m.List()[0].Port != a.Port {
			t.Fatal(r)
		}
	}
	_, e := m.MigratePortGroup([]byte(`{"portGroup":2,"reservedPorts":[6770]}`))
	portError(t, e, 3, "整机准备")
	out, e := m.MigratePortGroup([]byte(`{"portGroup":2,"occupiedPorts":[8768,8769,8770,8771,8772,8773,8774,8775]}`))
	portError(t, e, 4, "端口")
	if !out.Changed || len(out.Moved) != 0 {
		t.Fatal(out)
	}
	out, e = m.MigratePortGroup(nil)
	must(t, e)
	if len(out.Moved) != 1 || m.List()[1].Port != b.Port {
		t.Fatal(out)
	}
	m.records[a.ID].Port = 6779
	_, e = m.MigratePortGroup(nil)
	portError(t, e, 6, "端口组")
}

func TestPortGroupConfirmation(t *testing.T) {
	for _, test := range []struct {
		running  bool
		listener int
		ok       bool
	}{{true, 6768, false}, {true, 6775, true}, {false, 6768, false}, {false, 6775, false}, {false, 6774, true}} {
		m := New()
		a := create(t, m, CreateRequest{})
		if test.running {
			must(t, m.Start(a.ID))
		}
		body, _ := json.Marshal(map[string][]int{"listenersAfter": {test.listener}})
		r, e := m.SetPortObserved(a.ID, 6775, body)
		if test.ok {
			must(t, e)
		} else {
			portError(t, e, 6, "端口")
		}
		if !r.Changed || r.Port != 6775 || (r.State == "failed") == test.ok {
			t.Fatal(test, r)
		}
	}
}

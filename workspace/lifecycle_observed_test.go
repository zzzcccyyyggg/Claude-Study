package workspace

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

func lifecycleCreate(t *testing.T, m *Manager, q CreateRequest, setup bool) string {
	t.Helper()
	w, err := m.Create(q)
	if err != nil {
		t.Fatal(err)
	}
	if setup {
		if _, err = m.Setup(w.ID, SetupInput{}); err != nil {
			t.Fatal(err)
		}
	}
	return w.ID
}

func TestLifecycleResidualAndCapacity(t *testing.T) {
	m := NewWithLimits(Limits{MaxRunning: 1})
	first := lifecycleCreate(t, m, CreateRequest{}, true)
	second := lifecycleCreate(t, m, CreateRequest{}, true)
	failed, e := m.StartObserved(first, []byte(`{"failAt":"desktop"}`))
	if e == nil || !failed.Changed || failed.State != "failed" || failed.DerivedState != "failed" ||
		!failed.ServiceLive || failed.FailedStep == nil || *failed.FailedStep != "桌面服务" ||
		!failed.Lifecycle.Forward || failed.Lifecycle.Enabled || failed.Lifecycle.Desktop {
		t.Fatal(failed, e)
	}
	failed.Lifecycle.Trace[0] = "changed"
	failed.Components["rdp"] = false
	status, _ := m.LifecycleStatus(first)
	if status.Lifecycle.Trace[0] != "network" || !status.Components["rdp"] {
		t.Fatal("aliased view")
	}
	history := m.History(first)
	v, err := m.StartObserved(first, []byte(`{"firewallFailed":true}`))
	if err == nil || !reflect.DeepEqual(v, status) || !slices.Equal(m.History(first), history) {
		t.Fatal(v, err)
	}
	if _, e = m.StartObserved(second, nil); !errors.Is(e, ErrCapacity) {
		t.Fatal(e)
	}
	if err = m.UpdateCapacity(0, 0, 0); err != nil {
		t.Fatal(err)
	}
	v, err = m.StartObserved(first, nil)
	if err != nil || v.FailedStep != nil || v.DerivedState != "running" || !v.Lifecycle.DesktopOK || !v.Lifecycle.Enabled {
		t.Fatal(v, err)
	}
	v, err = m.StopObserved(first, []byte(`{"failAt":"service"}`))
	if err == nil || !v.ServiceLive || v.Lifecycle.Forward || v.Lifecycle.Desktop || v.DerivedState != "failed" {
		t.Fatal(v, err)
	}
	if err = m.UpdateCapacity(1, 1, 4096); err != nil {
		t.Fatal(err)
	}
	if _, e = m.StartObserved(second, nil); !errors.Is(e, ErrCapacity) {
		t.Fatal(e)
	}
	v, err = m.StopObserved(first, []byte(`{"failAt":"disable"}`))
	if err == nil || v.State != "failed" || v.DerivedState != "stopped" || v.ServiceLive || !v.Lifecycle.Enabled || !v.Lifecycle.Network {
		t.Fatal(v, err)
	}
	if _, e = m.StartObserved(second, nil); e != nil {
		t.Fatal(e)
	}
	v, err = m.StopObserved(first, nil)
	if err != nil || v.State != "stopped" || !v.Lifecycle.Network || v.Lifecycle.Enabled || v.FailedStep != nil {
		t.Fatal(v, err)
	}
}

func TestLifecycleAdmissionAndComponents(t *testing.T) {
	m := New()
	work := lifecycleCreate(t, m, CreateRequest{}, false)
	comm := lifecycleCreate(t, m, CreateRequest{Role: Comm, Target: work}, true)
	if err := m.SetComponent(comm, "rdp", false); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ id, raw string }{
		{work, `null`}, {work, `{} x`}, {work, `{"failAt":null}`}, {work, `{"failAt":""}`},
		{work, `{"failAt":"bad"}`}, {work, `{"failAt":"desktop"}`}, {work, `{"failAt":"control"}`},
		{work, `{"other":true}`}, {work, `{"controlChanged":true}`}, {comm, `{"failAt":"rdp"}`},
		{comm, `{"failAt":"network","failAt":"port"}`}, {comm, `{"failAt":"reload"}`},
		{comm, `{"exitCode":5}`}, {comm, `{"failAt":"network","exitCode":0}`},
	} {
		before := m.History(tc.id)
		v, e := m.StartObserved(tc.id, []byte(tc.raw))
		if e == nil || v.Changed || !slices.Equal(before, m.History(tc.id)) {
			t.Fatal(tc, v, e)
		}
	}
	v, e := m.StartObserved(work, []byte(`{"failAt":"enable"}`))
	if e == nil || v.State != "failed" || v.DerivedState != "running" || v.Lifecycle.DesktopInstalled {
		t.Fatal(v, e)
	}
	v, e = m.StartObserved(comm, []byte(`{"failAt":"control"}`))
	var se *SetupError
	if !errors.As(e, &se) || se.Step != "微信桥开关" || v.FailedStep == nil || *v.FailedStep != "内部错误" || v.ServiceLive {
		t.Fatal(v, e)
	}
	v, e = m.StartObserved(comm, []byte(`{"controlChanged":true}`))
	if e != nil || !slices.Equal(v.Lifecycle.Trace, []string{"control", "reload", "network", "isolation", "service", "environment", "port", "forward", "desktop", "enable"}) || !v.Lifecycle.DesktopOK || v.Lifecycle.RDP {
		t.Fatal(v, e)
	}
	v, e = m.StopObserved(comm, []byte(`{"failAt":"browser","exitCode":5}`))
	if e != nil || v.State != "stopped" || len(v.Lifecycle.Trace) != 7 {
		t.Fatal(v, e)
	}
}

func TestLifecycleBrowserAndFallback(t *testing.T) {
	m := New()
	id := lifecycleCreate(t, m, CreateRequest{}, true)
	v, e := m.StartObserved(id, []byte(`{"browserReady":true,"failAt":"browser"}`))
	if e == nil || !v.Lifecycle.BrowserDeployed || v.Lifecycle.Browser || v.Lifecycle.DesktopOK || !v.Lifecycle.RDPForward {
		t.Fatal(v, e)
	}
	v, e = m.StartObserved(id, nil)
	if e != nil || !v.Lifecycle.Browser || !v.Lifecycle.DesktopOK {
		t.Fatal(v, e)
	}
	for _, on := range []bool{false, true} {
		if err := m.SetComponent(id, "desktop", on); err != nil {
			t.Fatal(err)
		}
		v, e = m.LifecycleStatus(id)
		if e != nil || v.Lifecycle.Browser != on || v.Lifecycle.RDP != on || v.Lifecycle.Desktop != on || !v.Lifecycle.DesktopOK {
			t.Fatal(v, e)
		}
	}
	if e = m.Stop(id); e != nil {
		t.Fatal(e)
	}
	v, e = m.LifecycleStatus(id)
	if e != nil || v.ServiceLive || v.DerivedState != "stopped" || v.Lifecycle.Forward {
		t.Fatal(v, e)
	}
	if e = m.Destroy(id, true); e != nil {
		t.Fatal(e)
	}
	v, e = m.LifecycleStatus(id)
	if e != nil || v.DerivedState != "destroyed" {
		t.Fatal(v, e)
	}
}

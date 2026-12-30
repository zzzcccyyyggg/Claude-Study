package workspace

import (
	"errors"
	"slices"
	"testing"
)

func TestComponentGuardsAndDeferredStart(t *testing.T) {
	m := New()
	id := lifecycleCreate(t, m, CreateRequest{}, false)
	for _, c := range []string{"desktop", "rdp", "wxbridge"} {
		if r, err := m.ApplyComponent(id, c, false, nil); err == nil || r.Written || len(r.Trace) != 0 {
			t.Fatal(r, err)
		}
	}
	v, e := m.ApplyComponent(id, "files", true, nil)
	if e != nil || v.Applied || !v.Written || !slices.Equal(v.Trace, []string{"save"}) {
		t.Fatal(v, e)
	}
	if _, e = m.Setup(id, SetupInput{}); e != nil {
		t.Fatal(e)
	}
	if e = m.SetComponent(id, "desktop", false); e != nil {
		t.Fatal(e)
	}
	if e = m.SetComponent(id, "rdp", true); e == nil {
		t.Fatal("enabled rdp without desktop")
	}
	if e = m.Start(id); e != nil {
		t.Fatal(e)
	}
	state, _ := m.LifecycleStatus(id)
	if state.Lifecycle.Desktop || state.Lifecycle.RDP || !state.Components["rdp"] {
		t.Fatal(state)
	}
}

func TestComponentReceiptValidation(t *testing.T) {
	m := New()
	id := lifecycleCreate(t, m, CreateRequest{}, true)
	if e := m.Start(id); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{`null`, `[]`, `{"browser_unit":null}`, `{"unknown":1}`, `{"fail":"save"}`,
		`{"exit_code":5}`, `{"fail":"stop:rdp","exit_code":0}`, `{"fail":"stop:rdp","exit_code":256}`,
		`{"fail":"stop:rdp","fail":"stop:xrdp"}`, `{"fail":"start:rdp"}`, `{"fail":"stop:acl"}`, `{"browser_ready":"false"}`} {
		r, e := m.ApplyComponent(id, "desktop", false, []byte(raw))
		w, _ := m.Get(id)
		if !errors.Is(e, ErrInvalid) || r.Written || !w.Components["desktop"] || len(r.Trace) != 0 {
			t.Fatal(raw, r, e)
		}
	}
}

func TestComponentPartialServiceAndRetry(t *testing.T) {
	m := New()
	id := lifecycleCreate(t, m, CreateRequest{}, true)
	if e := m.Start(id); e != nil {
		t.Fatal(e)
	}
	off, e := m.ApplyComponent(id, "desktop", false, []byte(`{"fail":"stop:rdp","exit_code":5,"browser_unit":false}`))
	if e != nil || !off.Applied || !slices.Equal(off.Trace, []string{"save", "stop:novnc", "stop:rdp", "stop:xrdp", "stop:desktop", "disable:desktop,xrdp,rdp"}) {
		t.Fatal(off, e)
	}
	on, e := m.ApplyComponent(id, "desktop", true, []byte(`{"fail":"check:rdp","exit_code":5}`))
	v, _ := m.LifecycleStatus(id)
	if e == nil || !on.Written || on.Applied || !v.Components["desktop"] || !v.Lifecycle.Desktop || !v.Lifecycle.RDPPort || v.Lifecycle.RDPForward || v.Lifecycle.Browser || !m.HasPendingComponents() {
		t.Fatal(on, e, v)
	}
	ok, e := m.ApplyComponent(id, "desktop", true, []byte(`{"browser_unit":false}`))
	v, _ = m.LifecycleStatus(id)
	if e != nil || !v.Lifecycle.Browser || v.Lifecycle.BrowserDeployed || m.HasPendingComponents() || !slices.Equal(ok.Trace, []string{"save", "ensure:rdp", "start:desktop", "start:xrdp", "check:port", "start:rdp", "check:rdp", "start:novnc", "check:novnc", "enable:desktop,xrdp,rdp"}) {
		t.Fatal(ok, e, v)
	}
}

func TestComponentFileBestEffort(t *testing.T) {
	m := New()
	id := lifecycleCreate(t, m, CreateRequest{}, false)
	if e := m.Start(id); e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"daemon-reload", "enable:files,acl.timer", "start-noblock:acl", "start:acl.timer", "start:files", "prepare:files", "check:data"} {
		v, e := m.ApplyComponent(id, "files", true, []byte(`{"units_changed":true,"fail":"`+s+`"}`))
		fatal := s == "prepare:files" || s == "check:data" || s == "start:files"
		if !v.Written || v.Applied == fatal || (e != nil) != fatal || m.HasPendingComponents() != fatal || !fatal && v.Trace[len(v.Trace)-1] != "start:files" {
			t.Fatal(s, v, e)
		}
	}
	if e := m.Stop(id); e != nil {
		t.Fatal(e)
	}
	if e := m.Start(id); e != nil || m.HasPendingComponents() {
		t.Fatal(e)
	}
}

package workspace

import (
	"slices"
	"strings"
	"testing"
)

func forwarderFixture(t *testing.T) (*Manager, *unit, *unit) {
	t.Helper()
	m := New()
	w, err := m.Create(CreateRequest{})
	must(t, err)
	c, err := m.Create(CreateRequest{Role: Comm, Target: w.ID})
	must(t, err)
	return m, m.records[w.ID], m.records[c.ID]
}

func forwarderLive(port int) ForwarderState {
	return ForwarderState{Installed: true, Enabled: true, Port: port, Running: true, ActivePort: port}
}

func TestForwarderInstallation(t *testing.T) {
	var s ForwarderState
	var trace []string
	if e := s.install(6768, "", &trace); e != nil || s.Ready(6768) || s.ActivePort != 0 || s.Port != 6768 {
		t.Fatal(e, s)
	}
	if !s.start("", &trace) || s != forwarderLive(6768) || !s.Ready(6768) || s.Ready(6769) {
		t.Fatal(s)
	}
	if e := s.install(6768, "reload", &trace); e != nil || strings.Join(trace, ",") != "write,reload,enable,start,active,enable" {
		t.Fatal(e, trace)
	}
	for _, change := range []func(*ForwarderState){
		func(f *ForwarderState) { f.Installed = false },
		func(f *ForwarderState) { f.Enabled = false },
		func(f *ForwarderState) { f.Running = false },
		func(f *ForwarderState) { f.Port++ },
		func(f *ForwarderState) { f.ActivePort++ },
	} {
		stale := s
		change(&stale)
		if stale.Ready(6768) {
			t.Fatal(stale)
		}
	}
	if forwarderLive(0).Ready(0) {
		t.Fatal("empty port accepted")
	}
}

func TestForwarderInstallFaults(t *testing.T) {
	installed := ForwarderState{Installed: true, Port: 6768}
	for _, tc := range []struct {
		fault, step, trace string
		want               ForwarderState
	}{
		{"conflict", "单元文件冲突", "write", ForwarderState{}},
		{"write", "Orca 通道", "write", ForwarderState{}},
		{"reload", "Orca 通道", "write,reload", installed},
		{"enable", "Orca 通道", "write,reload,enable", installed},
	} {
		var s ForwarderState
		var trace []string
		e := s.install(6768, tc.fault, &trace)
		if e == nil || e.Code != 6 || e.Step != tc.step || s != tc.want || strings.Join(trace, ",") != tc.trace {
			t.Fatalf("%s: %v %v %v", tc.fault, e, s, trace)
		}
	}
}

func TestForwarderHooks(t *testing.T) {
	m, w, c := forwarderFixture(t)
	var trace []string
	for _, u := range []*unit{nil, w, c} {
		if m.ensureForwarder(u, "", &trace) != nil || m.stopForwarder(u, "stop", &trace) != nil || len(trace) > 0 {
			t.Fatal(trace)
		}
	}
	if _, ok := m.Forwarder(w.ID); ok {
		t.Fatal("work record accepted")
	}
	if m.OrcaLinkInvolved(w.ID) || m.OrcaLinkInvolved(c.ID) {
		t.Fatal("disabled link")
	}
	*c.Link = Link{Enabled: true, Paired: true}
	if !m.OrcaLinkInvolved(w.ID) || !m.OrcaLinkInvolved(c.ID) {
		t.Fatal("missing link")
	}
	if live := m.ensureForwarder(c, "", &trace); live == nil || !*live {
		t.Fatal(trace)
	}
	s, ok := m.Forwarder(c.ID)
	if !ok || s != forwarderLive(w.Port) {
		t.Fatal(s)
	}
	if e := m.stopForwarder(c, "", &trace); e != nil || c.forwarder.Running || c.forwarder.ActivePort != 0 || !c.forwarder.Enabled || !c.forwarder.Installed || c.forwarder.Port != w.Port || !c.Link.Paired || !s.Ready(w.Port) {
		t.Fatal(e, c.forwarder)
	}
	for _, fault := range []string{"conflict", "write", "enable", "start", "inactive"} {
		if live := m.ensureForwarder(c, fault, nil); live == nil || *live || !c.Link.Paired || c.forwarder.Ready(w.Port) || c.forwarder.ActivePort != 0 {
			t.Fatal(fault, c.forwarder, *c.Link)
		}
	}
	c.targetGeneration++
	trace = nil
	if live := m.ensureForwarder(c, "", &trace); live == nil || *live || len(trace) != 0 || !c.Link.Paired {
		t.Fatal(trace)
	}
}

func TestForwarderReconcileBeforeActive(t *testing.T) {
	for _, tc := range []struct {
		fault, trace string
	}{
		{"", "write,reload,enable,start,reconcile,active"},
		{"inactive", "write,reload,enable,start,reconcile,active"},
		{"start", "write,reload,enable,start,reconcile"},
		{"enable", "write,reload,enable,reconcile"},
		{"reload", "write,reload,reconcile"},
		{"write", "write,reconcile"},
		{"conflict", "write,reconcile"},
	} {
		m, _, c := forwarderFixture(t)
		*c.Link = Link{Enabled: true, Paired: true}
		var trace []string
		live := m.ensureForwarderWithReconcile(c, tc.fault, &trace, func() {
			trace = append(trace, "reconcile")
			if c.forwarder.Running != (tc.fault == "" || tc.fault == "inactive") {
				t.Fatalf("%s: premature probe or unexpected start %v", tc.fault, c.forwarder)
			}
		})
		if live == nil || *live != (tc.fault == "") || strings.Join(trace, ",") != tc.trace || !c.Link.Paired {
			t.Fatal(tc.fault, trace, c.forwarder, *c.Link)
		}
	}
	m, w, c := forwarderFixture(t)
	var trace []string
	unexpected := func() { t.Fatal("reconciliation without a valid link") }
	if m.ensureForwarderWithReconcile(c, "", &trace, unexpected) != nil {
		t.Fatal("disabled link")
	}
	c.Link.Enabled = true
	w.State = "destroyed"
	if live := m.ensureForwarderWithReconcile(c, "", &trace, unexpected); live == nil || *live || len(trace) != 0 {
		t.Fatal(trace)
	}
}

func TestForwarderDrop(t *testing.T) {
	enabled := ForwarderState{Installed: true, Enabled: true, Port: 6768}
	installed := ForwarderState{Installed: true, Port: 6768}
	for _, tc := range []struct {
		fault, trace string
		fails        bool
		want         ForwarderState
	}{
		{"stop", "stop", true, forwarderLive(6768)},
		{"disable", "stop,disable", true, enabled},
		{"delete", "stop,disable,delete,reload", false, installed},
		{"reload", "stop,disable,delete,reload", true, ForwarderState{}},
		{"", "stop,disable,delete,reload", false, ForwarderState{}},
	} {
		s := forwarderLive(6768)
		var trace []string
		e := s.drop(tc.fault, &trace)
		if (e != nil) != tc.fails || e != nil && (e.Code != 6 || e.Step != "Orca 通道") || s != tc.want || strings.Join(trace, ",") != tc.trace {
			t.Fatalf("%s: %v %v %v", tc.fault, e, s, trace)
		}
	}
	var missing ForwarderState
	var trace []string
	if e := missing.drop("", &trace); e != nil || strings.Join(trace, ",") != "stop,disable,delete,reload" || missing != (ForwarderState{}) {
		t.Fatal(e, trace, missing)
	}
}

func TestForwarderPairUnit(t *testing.T) {
	const completed = "pair-write,reload,pair-start,pair-status,pair-delete,pair-reload"
	for _, tc := range []struct{ fault, message, trace string }{
		{"", "", completed},
		{"cleanup", "", completed},
		{"conflict", "已有同名文件不是本系统生成的，不覆盖", "pair-write,pair-delete,pair-reload"},
		{"reload", "这一步失败", "pair-write,reload,pair-delete,pair-reload"},
		{"rejected", "配对凭据不对", completed},
		{"noCLI", "通讯区里还没有 orca 命令行（先启动一次通讯区里的 Orca）", completed},
		{"failed", "配对没有成功", completed},
	} {
		s := forwarderLive(6768)
		want := s
		want.PairUnit = tc.fault == "cleanup"
		var trace []string
		e := s.pair(tc.fault, &trace)
		if (e != nil) != (tc.message != "") || e != nil && (e.Code != 6 || e.Message != tc.message) || strings.Join(trace, ",") != tc.trace || s != want {
			t.Fatalf("%s: %v %v %v", tc.fault, e, trace, s)
		}
		if e = s.pair("", nil); e != nil || s.PairUnit || !s.Ready(6768) {
			t.Fatal(e, s)
		}
	}
}

func TestForwarderTargetPortChanged(t *testing.T) {
	m, w, c := forwarderFixture(t)
	second, err := m.Create(CreateRequest{Role: Comm, Target: w.ID})
	must(t, err)
	third, err := m.Create(CreateRequest{Role: Comm, Target: w.ID})
	must(t, err)
	stopped, disabled := m.records[second.ID], m.records[third.ID]
	*c.Link = Link{Enabled: true, Paired: true}
	*stopped.Link = *c.Link
	c.State = "running"
	c.forwarder = forwarderLive(w.Port)
	stopped.forwarder = ForwarderState{Installed: true, Enabled: true, Port: w.Port}
	w.Port += 20
	var trace []string
	touched := m.targetPortChanged(w.ID, "", &trace)
	if !slices.Equal(touched, []string{c.ID, stopped.ID}) || strings.Join(trace, ",") != "write,reload,restart,write,reload" {
		t.Fatal(touched, trace)
	}
	if c.Link.Paired || stopped.Link.Paired || !c.forwarder.Ready(w.Port) || stopped.forwarder != (ForwarderState{Installed: true, Enabled: true, Port: w.Port}) || disabled.forwarder != (ForwarderState{}) {
		t.Fatal(c.forwarder, stopped.forwarder, disabled.forwarder)
	}
	trace = nil
	m.targetPortChanged(w.ID, "", &trace)
	if !slices.Equal(trace, []string{"restart"}) {
		t.Fatal(trace)
	}
}

func TestForwarderPortFailures(t *testing.T) {
	m, w, c := forwarderFixture(t)
	old := forwarderLive(w.Port)
	w.Port += 20
	c.State = "running"
	for _, tc := range []struct {
		fault, trace string
		want         ForwarderState
	}{
		{"conflict", "write", old},
		{"write", "write", old},
		{"reload", "write,reload", ForwarderState{Installed: true, Enabled: true, Port: w.Port, Running: true, ActivePort: old.Port}},
		{"restart", "write,reload,restart", ForwarderState{Installed: true, Enabled: true, Port: w.Port}},
	} {
		*c.Link = Link{Enabled: true, Paired: true}
		c.forwarder = old
		var trace []string
		touched := m.targetPortChanged(w.ID, tc.fault, &trace)
		if !slices.Equal(touched, []string{c.ID}) || !c.Link.Enabled || c.Link.Paired || c.forwarder.Ready(w.Port) || c.forwarder != tc.want || strings.Join(trace, ",") != tc.trace {
			t.Fatal(tc.fault, touched, trace, c.forwarder, *c.Link)
		}
		if c.forwarder.active("", nil) != tc.want.Running {
			t.Fatal("process probe conflated running and route readiness", tc.fault, c.forwarder)
		}
	}
}

func TestForwarderRetireReusedTarget(t *testing.T) {
	m, w, c := forwarderFixture(t)
	*c.Link = Link{Enabled: true, Paired: true}
	c.forwarder = forwarderLive(w.Port)
	// Simulate a stale communication record surviving reuse of the work ID.
	w.generation++
	other, err := m.Create(CreateRequest{Role: Comm, Target: w.ID})
	must(t, err)
	current := m.records[other.ID]
	*current.Link = *c.Link
	current.forwarder = c.forwarder
	var trace []string
	if n := m.retireForwarders(w.ID, "", &trace); n != 1 || strings.Join(trace, ",") != "stop,disable,delete,reload" {
		t.Fatal(n, trace)
	}
	if *current.Link != (Link{}) || current.forwarder != (ForwarderState{}) || !c.Link.Enabled || !c.Link.Paired || !c.forwarder.Ready(w.Port) {
		t.Fatal(*current.Link, current.forwarder, *c.Link, c.forwarder)
	}
	if n := m.retireForwarders(c.ID, "", nil); n != 1 || *c.Link != (Link{}) || c.forwarder != (ForwarderState{}) {
		t.Fatal(n, *c.Link, c.forwarder)
	}
}

func TestForwarderRetire(t *testing.T) {
	m, w, c := forwarderFixture(t)
	*c.Link = Link{Enabled: true, Paired: true}
	*c.Xfer = Xfer{Enabled: true, Keyed: true}
	c.forwarder = forwarderLive(w.Port)
	if n := m.retireForwarders(w.ID, "stop", nil); n != 1 || *c.Link != (Link{}) || !c.forwarder.Running || m.OrcaLinkInvolved(w.ID) || !c.Xfer.Enabled || !c.Xfer.Keyed {
		t.Fatal(n, *c.Link, c.forwarder, *c.Xfer)
	}
	if n := m.retireForwarders(w.ID, "", nil); n != 0 || !c.forwarder.Running {
		t.Fatal(n, c.forwarder)
	}
	if n := m.retireForwarders(c.ID, "", nil); n != 1 || c.forwarder != (ForwarderState{}) {
		t.Fatal(n, c.forwarder)
	}
}

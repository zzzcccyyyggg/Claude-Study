package workspace

import (
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
)

func wantSetupError(t *testing.T, err error, code int, step string) {
	t.Helper()
	var e *SetupError
	if !errors.As(err, &e) || e.Code != code || e.Step != step {
		t.Fatalf("want %d %s, got %#v", code, step, err)
	}
}
func setupView(t *testing.T, m *Manager, id string) SetupView {
	t.Helper()
	v, e := m.SetupStatus(id)
	must(t, e)
	return v
}

func TestSetupMask(t *testing.T) {
	for n := -1; n <= 256; n++ {
		names, ok := SetupMissing(n)
		valid := n == 0 || n >= 101 && n <= 107 || n >= 116 && n <= 123
		if ok != valid || (names != nil) != ok {
			t.Fatalf("%d %v %v", n, names, ok)
		}
	}
	if names, _ := SetupMissing(123); !slices.Equal(names, []string{"codex", "claude", "grok", "antigravity"}) {
		t.Fatal(names)
	}
}

func TestSetupAdmissionAndRetry(t *testing.T) {
	m := New()
	_, e := m.Setup("ws08", SetupInput{})
	wantSetupError(t, e, 7, "状态")
	w, e := m.Allocate(CreateRequest{})
	must(t, e)
	_, e = m.Setup(w.ID, SetupInput{})
	wantSetupError(t, e, 3, "状态")
	must(t, m.Fail(w.ID))
	_, e = m.Setup(w.ID, SetupInput{})
	wantSetupError(t, e, 3, "环境安装")
	must(t, m.Provision(w.ID))
	history := m.History(w.ID)
	for _, c := range []struct {
		q    SetupInput
		step string
	}{
		{SetupInput{FirewallFailed: true}, "整机准备"},
		{SetupInput{NoSetupUnit: true}, "环境安装"},
		{SetupInput{HostPackages: &HostPackageRequest{}}, "整机软件包"},
	} {
		_, e = m.Setup(w.ID, c.q)
		wantSetupError(t, e, 3, c.step)
		if !slices.Equal(history, m.History(w.ID)) {
			t.Fatal("precondition consumed a transition")
		}
	}
	for _, c := range []struct {
		q    SetupInput
		code int
		step string
	}{
		{SetupInput{NetworkFailed: true}, 6, "网络"},
		{SetupInput{IsolationFailed: true}, 6, "网络隔离"},
		{SetupInput{EgressUnhealthy: true}, 3, "代理出口"},
		{SetupInput{ExitCode: 108}, 6, "环境安装"},
		{SetupInput{ResultMissing: true}, 6, "环境安装"},
	} {
		_, e = m.Setup(w.ID, c.q)
		wantSetupError(t, e, c.code, c.step)
		v := setupView(t, m, w.ID)
		if v.State != "failed" || v.FailedStep == nil || *v.FailedStep != c.step || v.SetupVersion != 0 || len(v.Agents) != 0 {
			t.Fatal(v)
		}
	}
	r, e := m.Setup(w.ID, SetupInput{ExitCode: 118})
	must(t, e)
	if r.State != "stopped" || r.SetupVersion != 1 || !slices.Equal(r.SetupMissing, []string{"claude", "antigravity"}) {
		t.Fatal(r)
	}
	r.SetupMissing[0] = "ignored"
	v := setupView(t, m, w.ID)
	if v.FailedStep != nil || v.Agents[1].State != "absent" || v.Agents[2].State != "ok" || len(v.AgentsBroken) > 0 || v.SetupMissing[0] != "claude" {
		t.Fatal(v)
	}
	_, e = m.Setup(w.ID, SetupInput{StartFailed: true})
	wantSetupError(t, e, 6, "环境安装")
	v = setupView(t, m, w.ID)
	if v.SetupVersion != 1 || len(v.SetupMissing) != 2 || v.State != "failed" {
		t.Fatal(v)
	}
	_, e = m.Setup(w.ID, SetupInput{})
	must(t, e)
	must(t, m.Start(w.ID))
	_, e = m.Setup(w.ID, SetupInput{})
	wantSetupError(t, e, 3, "状态")
	if got := setupView(t, m, w.ID); got.State != "running" || len(got.SetupMissing) != 0 || got.FailedStep != nil {
		t.Fatal(got)
	}
}

func TestSetupCommunicationAndPendingEgress(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{RequireMihomo: true})
	_, e := m.Setup(w.ID, SetupInput{})
	wantSetupError(t, e, 3, "代理出口")
	if got := setupView(t, m, w.ID); got.State != "failed" || !got.EgressPending {
		t.Fatal(got)
	}
	c := create(t, m, CreateRequest{Role: Comm, Target: w.ID})
	_, e = m.Setup(c.ID, SetupInput{CommPackages: &CommPackageRequest{}})
	wantSetupError(t, e, 3, "通讯区软件")
	_, e = m.Setup(c.ID, SetupInput{NPMBusy: true})
	must(t, e)
	if got := setupView(t, m, c.ID); got.SetupVersion != 1 || len(got.Agents) != 0 || len(got.SetupMissing) != 0 {
		t.Fatal(got)
	}
	_, e = m.RepairAgents(c.ID, SetupInput{})
	wantSetupError(t, e, 3, "智能体")
	_, e = m.Agent(c.ID, "check", "all", SetupInput{})
	wantSetupError(t, e, 3, "智能体")
}

func TestSetupAgentActionsAndRollback(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	_, e := m.Agent(id, "install", "codex", SetupInput{})
	wantSetupError(t, e, 3, "智能体")
	version := "1.2.3"
	must(t, m.SetAgentSnapshot(id, AgentSnapshot{SetupVersion: 1, SetupMissing: []string{"claude", "codex"}, Agents: []AgentStatus{
		{ID: "codex", State: "broken", Version: &version}, {ID: "claude", State: "absent"}, {ID: "grok", State: "ok", Version: &version},
	}}))
	version = "2.0.0"
	before := setupView(t, m, id)
	if *before.Agents[0].Version != "1.2.3" || !slices.Equal(before.AgentsBroken, []string{"codex"}) || before.SetupMissing[0] != "codex" {
		t.Fatal(before)
	}
	for _, bad := range []AgentSnapshot{
		{SetupVersion: -1}, {SetupVersion: 1, SetupMissing: []string{"codex", "codex"}},
		{SetupVersion: 1, Agents: []AgentStatus{{ID: "grok", State: "ok"}, {ID: "grok", State: "broken"}}},
		{SetupVersion: 1, Agents: []AgentStatus{{ID: "grok", State: "unknown"}}},
	} {
		if !errors.Is(m.SetAgentSnapshot(id, bad), ErrInvalid) {
			t.Fatal(bad)
		}
	}
	_, e = m.RepairAgents(id, SetupInput{NPMBusy: true})
	wantSetupError(t, e, 5, "智能体")
	_, e = m.RepairAgents(id, SetupInput{IsolationFailed: true})
	wantSetupError(t, e, 6, "网络隔离")
	_, e = m.Agent(id, "update", "codex", SetupInput{ExitCode: 75})
	wantSetupError(t, e, 5, "智能体")
	_, e = m.Agent(id, "uninstall", "grok", SetupInput{ResultMissing: true})
	wantSetupError(t, e, 6, "智能体")
	_, e = m.Agent(id, "check", "all", SetupInput{CheckFailed: true})
	wantSetupError(t, e, 6, "智能体")
	if !reflect.DeepEqual(before, setupView(t, m, id)) {
		t.Fatal("failed jobs modified snapshot")
	}
	must(t, m.Start(id))
	history := m.History(id)
	check := SetupInput{NetworkFailed: true, NPMBusy: true, CheckedAt: 999, Latest: map[string]string{"codex": "1.2.4", "grok": "_bad_"}}
	out, e := m.Agent(id, "check", "all", check)
	must(t, e)
	if !slices.Equal(out.SetupMissing, before.SetupMissing) || out.Agents[0].Latest != "1.2.4" || out.Agents[2].Latest != "" || out.Agents[3].CheckedAt != 999 {
		t.Fatal(out)
	}
	*out.Agents[0].Version = "0.0.0"
	if *setupView(t, m, id).Agents[0].Version != "1.2.3" {
		t.Fatal("mutable version alias")
	}
	out, e = m.Agent(id, "install", "claude", SetupInput{CheckFailed: true, Latest: map[string]string{"claude": "1.0.1"}})
	must(t, e)
	if !slices.Equal(out.SetupMissing, []string{"codex"}) || out.Agents[1].State != "ok" || *out.Agents[1].Version != "1.0.1" {
		t.Fatal(out)
	}
	out, e = m.Agent(id, "update", "claude", SetupInput{Latest: map[string]string{"claude": "2.0.1"}})
	must(t, e)
	if *out.Agents[1].Version != "2.0.1" {
		t.Fatal(out)
	}
	_, e = m.Agent(id, "uninstall", "claude", SetupInput{})
	must(t, e)
	out, e = m.RepairAgents(id, SetupInput{ExitCode: 101})
	must(t, e)
	if !slices.Equal(out.AgentsBroken, []string{"codex"}) {
		t.Fatal(out)
	}
	out, e = m.RepairAgents(id, SetupInput{NetworkFailed: true})
	must(t, e)
	if len(out.AgentsBroken) != 0 || len(out.SetupMissing) != 0 || out.Agents[0].State != "ok" || out.Agents[1].State != "absent" || out.Agents[1].Version != nil || out.Agents[3].State != "absent" {
		t.Fatal(out)
	}
	if !slices.Equal(history, m.History(id)) {
		t.Fatal("agent job changed workspace lifecycle")
	}
	_, e = m.Agent(id, "update", "antigravity", SetupInput{NPMBusy: true})
	must(t, e)
	for _, pair := range [][2]string{{"install", "deepseek"}, {"check", "claude"}, {"upgrade", "all"}, {"uninstall", "all"}} {
		_, e = m.Agent(id, pair[0], pair[1], SetupInput{})
		wantSetupError(t, e, 2, "参数校验")
	}
}

func TestSetupBusyConcurrencyAndReuse(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	r, e := m.Setup(id, SetupInput{NPMBusy: true})
	must(t, e)
	if !slices.Equal(r.SetupMissing, []string{"codex", "claude", "grok"}) || setupView(t, m, id).Agents[3].State != "ok" {
		t.Fatal(r)
	}
	var wg sync.WaitGroup
	for _, agent := range []string{"codex", "claude", "grok"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := m.Agent(id, "install", agent, SetupInput{}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if v := setupView(t, m, id); len(v.SetupMissing) > 0 {
		t.Fatal(v)
	}
	must(t, m.Destroy(id, true))
	_, e = m.RepairAgents(id, SetupInput{})
	wantSetupError(t, e, 7, "状态")
	if len(setupView(t, m, id).Agents) != 0 {
		t.Fatal("retired observation")
	}
	must(t, m.Destroy(id, false))
	if create(t, m, CreateRequest{}).ID != id || setupView(t, m, id).SetupVersion != 0 {
		t.Fatal("reused stale setup")
	}
}

package workspace

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const egressFrame = "egress ok=1 ms=12 at=100 n=2 fails=0 kind=- h=x,0,12"

func egressErr(t *testing.T, err error, code int, step string) {
	t.Helper()
	var se *SetupError
	if !errors.As(err, &se) || se.Code != code || se.Step != step {
		t.Fatalf("%#v", err)
	}
}

func TestEgressManagedLifecycle(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{RequireMihomo: true})
	var c SourceCatalog
	var e EgressState
	apply := func(action, body string) (any, error) { return e.Apply(action, w.ID, []byte(body), 100, m, &c) }
	egressErr(t, e.CheckStart(w.ID, m), 3, egressStep)
	for _, raw := range []string{"", "{}", `{"direct":false}`, `{"direct":1}`, `{"direct":true,"extra":true}`} {
		_, err := apply("clear-egress", raw)
		egressErr(t, err, 3, egressStep)
	}
	for _, raw := range []string{"", "{}", `{"mode":"pinned"}`, `{"mode":"follow","source":"s1"}`, `{"mode":"pinned","name":" 甲","source":"s1"}`, `{"mode":"blocked","mode":"follow"}`, `{"type":"custom"}`} {
		_, err := apply("set-egress", raw)
		egressErr(t, err, 2, "参数校验")
	}
	_, err := apply("test-egress", "")
	egressErr(t, err, 3, egressStep)
	if e.Revision() != 0 {
		t.Fatal("precondition changed state")
	}
	_, err = apply("set-egress", `{"mode":"follow"}`)
	must(t, err)
	must(t, e.CheckStart(w.ID, m))
	v, err := e.Status(w.ID, 100, m, &c)
	must(t, err)
	if !v.Configured || v.Pending || v.OK || v.Mihomo.Reason == nil || *v.Mihomo.Reason != "no-default" {
		t.Fatal(v)
	}
	_, err = c.Apply("add", []byte(`{"kind":"manual","name":"示例甲"}`), 100, m.List())
	must(t, err)
	_, err = c.Apply("default", []byte(`{"source":"s1","name":"示例甲"}`), 100, m.List())
	must(t, err)
	q := `{"active":"active","sub":"running","listening":true,"restarts":"3","guard":true,"statusText":"` + egressFrame + `"}`
	r, err := apply("observe", q)
	must(t, err)
	v = r.(EgressStatus)
	if !v.OK || v.Health == nil || v.Health.N != 2 || v.Guard == nil || !*v.Guard || *v.Restarts != 3 || v.Mihomo.Effective.Name != "示例甲" {
		t.Fatal(v)
	}
	*v.Guard = false
	v.Mihomo.Effective.Name = "假"
	v, err = e.Status(w.ID, 100, m, &c)
	must(t, err)
	if !*v.Guard || v.Mihomo.Effective.Name != "示例甲" {
		t.Fatal("mutable status")
	}
	must(t, m.Start(w.ID))
	_, err = apply("set-egress", `{"mode":"follow"}`)
	egressErr(t, err, 3, "状态")
	_, err = apply("clear-egress", `{"direct":true}`)
	egressErr(t, err, 3, "状态")
	_, err = apply("set-egress", `{"mode":"blocked"}`)
	must(t, err)
	v, err = e.Status(w.ID, 100, m, &c)
	must(t, err)
	if v.Health != nil || *v.Mihomo.Reason != "disabled" {
		t.Fatal(v)
	}
	must(t, m.Stop(w.ID))
	_, err = apply("clear-egress", `{"direct":true}`)
	must(t, err)
	v, err = e.Status(w.ID, 100, m, &c)
	must(t, err)
	if v.Configured || v.Pending || c.Reference(w.ID, 100).Mode != "" {
		t.Fatal(v)
	}
}

func TestEgressFailureStages(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{RequireMihomo: true}).ID
	var c SourceCatalog
	var e EgressState
	_, err := c.Apply("add", []byte(`{"kind":"manual","name":"示例甲"}`), 100, m.List())
	must(t, err)
	set := func(fault string) error {
		_, err := e.ApplyObserved("set-egress", id, []byte(`{"mode":"pinned","source":"s1","name":"示例甲"}`), 100, m, &c, EgressFixture{Fault: fault})
		return err
	}
	for _, failure := range []string{"missing", "changed", "source-changed", "conflict", "write"} {
		if set(failure) == nil || e.Revision() != 0 || c.Reference(id, 100).Mode != "" {
			t.Fatal(failure)
		}
	}
	egressErr(t, set("apply"), 6, egressStep)
	v, err := e.Status(id, 100, m, &c)
	must(t, err)
	if !v.Configured || v.Pending || *v.Mihomo.Reason != "not-applied" || v.Mihomo.Effective != nil {
		t.Fatal(v)
	}
	must(t, set(""))
	egressErr(t, set("guard"), 6, egressStep)
	egressErr(t, e.CheckStart(id, m), 6, egressStep)
	must(t, set(""))
	must(t, e.CheckStart(id, m))
	must(t, m.Destroy(id, false))
	w := create(t, m, CreateRequest{})
	v, err = e.Status(w.ID, 100, m, &c)
	must(t, err)
	if id != w.ID || v.Configured {
		t.Fatal("inherited retired allocation")
	}
}

func TestEgressTestReadOnly(t *testing.T) {
	m := New()
	id := create(t, m, CreateRequest{}).ID
	var c SourceCatalog
	var e EgressState
	_, err := e.Apply("set-egress", id, []byte(`{"mode":"follow"}`), 100, m, &c)
	must(t, err)
	rev := e.Revision()
	for _, v := range []struct {
		frames  []string
		timeout bool
		n       int
	}{
		{nil, true, 2}, {[]string{"bad", egressFrame}, true, 2},
		{append(make([]string, 25), strings.Replace(egressFrame, "n=2", "n=3", 1)), false, 3},
	} {
		b, _ := json.Marshal(map[string]any{"active": "active", "sub": "running", "statusText": egressFrame, "frames": append([]string{}, v.frames...)})
		r, err := e.Apply("test-egress", id, b, 101, m, &c)
		must(t, err)
		o := r.(EgressTest)
		if !o.Forwarder || o.TimedOut != v.timeout || o.Health.N != v.n || rev != e.Revision() {
			t.Fatal(o)
		}
	}
}

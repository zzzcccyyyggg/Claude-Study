package workspace

import (
	"errors"
	"slices"
	"testing"
)

func lifecycleErr(t *testing.T, e error, code int, step string) {
	t.Helper()
	var se *SetupError
	if !errors.As(e, &se) || se.Code != code || se.Step != step {
		t.Fatalf("wanted %v %v got %#v", code, step, e)
	}
}

func TestProvisionObservedAdmissionAndRetry(t *testing.T) {
	m := New()
	rec, e := m.Allocate(CreateRequest{User: "sample", CPUs: 3, MemoryMB: 4096})
	must(t, e)
	id := rec.ID
	v, e := m.ProvisionObserved(id, []byte(`{"firewallFailed":true}`))
	lifecycleErr(t, e, 3, "整机准备")
	if v.Changed || v.State != "allocating" || len(m.History(id)) != 1 {
		t.Fatal(v)
	}
	v, e = m.ProvisionObserved(id, []byte(`{"owner":"foreign"}`))
	lifecycleErr(t, e, 6, "用户")
	if !v.Changed || v.State != "failed" {
		t.Fatal(v)
	}
	_, e = m.Setup(id, SetupInput{})
	lifecycleErr(t, e, 3, "环境安装")
	_, e = m.ProvisionObserved(id, []byte(`{"failStep":"单元文件冲突"}`))
	lifecycleErr(t, e, 6, "单元文件冲突")
	_, e = m.ProvisionObserved(id, []byte(`{"osFailed":true}`))
	lifecycleErr(t, e, 3, "整机准备")
	view, _ := m.SetupStatus(id)
	if view.FailedStep == nil || *view.FailedStep != "单元文件冲突" {
		t.Fatal(view)
	}
	v, e = m.ProvisionObserved(id, nil)
	must(t, e)
	if v.State != "stopped" || !v.Changed || !slices.Equal(m.History(id), []string{
		"allocating", "provisioning", "failed", "provisioning", "failed", "provisioning", "stopped"}) {
		t.Fatal(v, m.History(id))
	}
	_, e = m.Setup(id, SetupInput{})
	must(t, e)
	_, e = m.ProvisionObserved(id, []byte(`{"failStep":"微信桥开关"}`))
	must(t, e)
	view, _ = m.SetupStatus(id)
	if view.FailedStep != nil || view.SetupVersion != 1 || view.CPUs != 3 || view.MemoryMB != 4096 || view.Port != rec.Port {
		t.Fatal(view)
	}
	must(t, m.Start(id))
	before := m.History(id)
	v, e = m.ProvisionObserved(id, []byte(`{"osFailed":true}`))
	must(t, e)
	if v.Changed || v.State != "running" || !slices.Equal(before, m.History(id)) {
		t.Fatal(v)
	}
}

func TestProvisionObservedRoleAndDiagnosis(t *testing.T) {
	m := New()
	w := create(t, m, CreateRequest{})
	c, e := m.Allocate(CreateRequest{Role: Comm, Target: w.ID})
	must(t, e)
	for _, v := range []struct {
		body, step string
		code       int
	}{
		{`{"failStep":"通讯区软件"}`, "通讯区软件", 6}, {`{"bridgeMissing":true}`, "通讯区软件", 3}, {`{"failStep":"微信桥开关"}`, "微信桥开关", 6},
	} {
		out, e := m.ProvisionObserved(c.ID, []byte(v.body))
		lifecycleErr(t, e, v.code, v.step)
		view, _ := m.SetupStatus(c.ID)
		if !out.Changed || view.FailedStep == nil || *view.FailedStep != "内部错误" {
			t.Fatal(view)
		}
	}
	_, e = m.ProvisionObserved(c.ID, nil)
	must(t, e)
	if !m.ValidTarget(c.ID) {
		t.Fatal("target lost")
	}
	for _, raw := range []string{`{"failStep":"bad"}`, `{"owner":"unknown"}`, `{"osFailed":false,"osFailed":true}`, `{"other":null}`, `[]`} {
		out, e := m.ProvisionObserved(c.ID, []byte(raw))
		lifecycleErr(t, e, 2, "参数校验")
		if out.Changed {
			t.Fatal(raw)
		}
	}
}

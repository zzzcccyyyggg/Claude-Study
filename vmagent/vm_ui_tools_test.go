package vmagent

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"testing"
	"wscompute/vmproto"
)

const ownerToolsPath = "/api/vm/tools"

func TestVMOwnerToolListAndRemove(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	if r := g.HandleToolsUI(t.Context(), "GET", ownerToolsPath, nil); r.Status != 409 {
		t.Fatal(r)
	}
	configure(t, g)
	list := func() []VMOwnerTool {
		t.Helper()
		r := g.HandleToolsUI(t.Context(), "GET", ownerToolsPath, nil)
		var v struct {
			Tools []VMOwnerTool `json:"tools"`
		}
		if r.Status != 200 || r.Header["Content-Type"] != "application/json" || json.Unmarshal(r.Body, &v) != nil || v.Tools == nil {
			t.Fatal(r, string(r.Body))
		}
		return v.Tools
	}
	if len(list()) != 0 {
		t.Fatal("nonempty inventory")
	}
	pins, e := vmproto.Catalog(runtime.GOARCH)
	if e != nil {
		t.Fatal(e)
	}
	if e = j.SeedToolReceipts([]string{pins[0].ID}, []string{"jq"}); e != nil {
		t.Fatal(e)
	}
	r, e := j.toolDir()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	s, e := readReceipts(r)
	if e != nil {
		t.Fatal(e)
	}
	s.Base = []string{"jq"}
	for i := 0; i < 65; i++ {
		s.Apt.Pending = append(s.Apt.Pending, fmt.Sprintf("pkg%03d", i))
	}
	s.Apt.Failed = []string{"pkg064"}
	if e = saveReceipts(r, s); e != nil {
		t.Fatal(e)
	}
	items := list()
	if len(items) != 67 || items[0].Name != "jq" || items[0].Reason != "系统盘自带的软件包" || items[0].Removable || items[65].Status != "待恢复" || items[66].Status != "已安装" || !items[66].Removable {
		t.Fatal(items)
	}
	drop := func(item VMOwnerTool, want int) {
		t.Helper()
		b, _ := json.Marshal(map[string]string{"kind": item.Kind, "name": item.Name})
		got := g.HandleToolsUI(t.Context(), "POST", ownerToolsPath+"/remove", b)
		if got.Status != want {
			t.Fatal(item, got.Status, string(got.Body))
		}
	}
	drop(items[0], 409)
	drop(items[65], 200)
	drop(items[65], 409)
	drop(items[66], 200)
	if len(list()) != 65 {
		t.Fatal("stale list")
	}
	next, e := readReceipts(r)
	if e != nil || len(next.Tools) != 0 || len(next.Apt.Failed) != 0 || len(next.Apt.Packages) != 1 || len(next.Apt.Pending) != 64 {
		t.Fatal(next, e)
	}
}
func TestVMOwnerToolRequests(t *testing.T) {
	var offline *GuestSession
	if offline.HandleToolsUI(t.Context(), "GET", ownerToolsPath, nil).Status != 409 {
		t.Fatal("offline")
	}
	j := testJobs(t)
	g := j.AttachGuest()
	configure(t, g)
	if e := j.SeedToolReceipts(nil, []string{"jq"}); e != nil {
		t.Fatal(e)
	}
	remove := ownerToolsPath + "/remove"
	if r := g.HandleToolsUI(t.Context(), "GET", remove, nil); r.Status != 405 || r.Header["Allow"] != "POST" {
		t.Fatal(r)
	}
	for _, s := range []string{`{}`, `{"name":"jq","kind":"apt","name":"jq"}`, `{"kind":"apt","name":"jq","confirm":true}`, `{"kind":"apt","name":"../jq"}`, `{"kind":"fixed","name":"jq"}`, `{"kind":"apt","name":"jq"}{}`} {
		if r := g.HandleToolsUI(t.Context(), "POST", remove, []byte(s)); r.Status != 400 {
			t.Fatal(s, r)
		}
	}
	b := []byte(`{"name":"jq","kind":"apt"}`)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if g.HandleToolsUI(ctx, "POST", remove, b).Status != 409 {
		t.Fatal("cancelled")
	}
	next := j.AttachGuest()
	defer next.Close()
	configure(t, next)
	if g.HandleToolsUI(t.Context(), "POST", remove, b).Status != 409 {
		t.Fatal("stale")
	}
	if r := next.HandleToolsUI(t.Context(), "POST", remove, b); r.Status != 200 {
		t.Fatal(r)
	}
}

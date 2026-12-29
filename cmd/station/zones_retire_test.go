package main

import (
	"encoding/json"
	"slices"
	"testing"

	"wscompute/workspace"
)

func retireAdmin(f *collectionFlow, ok bool, payload string, args ...string) row {
	f.t.Helper()
	q := &adminInput{Argv: args}
	if payload != "" {
		q.Payload = json.RawMessage(payload)
	}
	r := f.send(zoneInput{Op: "admin", Admin: q}, "admin")
	if r["ok"] != ok {
		f.t.Fatalf("%v: %#v", args, r)
	}
	return r
}

func TestZoneRetireProvisionResume(t *testing.T) {
	f := collectionStart(t, true)
	retireAdmin(f, true, "", "allocate")
	n := len(f.z.history.Events)
	r := retireAdmin(f, false, `{"osFailed":true}`, "provision", "ws01")
	if r["changed"] != nil || r["code"] != 3 || len(f.z.history.Events) != n {
		t.Fatal(r)
	}
	r = retireAdmin(f, false, `{"failStep":"生成单元"}`, "provision", "ws01")
	if r["changed"] != true || r["code"] != 6 || len(f.z.history.Events) != n+1 {
		t.Fatal(r)
	}
	f.restart()
	v, err := f.z.manager.SetupStatus("ws01")
	if err != nil || v.FailedStep == nil || *v.FailedStep != "生成单元" {
		t.Fatal(v, err)
	}
	r = retireAdmin(f, true, "", "provision", "ws01")
	if p := r["data"].(workspace.ProvisionResult); p.State != "stopped" || !p.Changed {
		t.Fatal(p)
	}
	retireAdmin(f, true, "", "setup", "ws01")
	retireAdmin(f, true, "", "start", "ws01")
	r = retireAdmin(f, true, `{"osFailed":true}`, "provision", "ws01")
	if p := r["data"].(workspace.ProvisionResult); p.State != "running" || p.Changed {
		t.Fatal(p)
	}
	f.restart()
	v, err = f.z.manager.SetupStatus("ws01")
	if err != nil || v.FailedStep != nil || v.SetupVersion != 1 {
		t.Fatal(v, err)
	}
	r = retireAdmin(f, true, `{"leftovers":["files"]}`, "destroy", "ws01", "--keep-home")
	if d := r["data"].(row); d["homeKept"] != true || !slices.Equal(d["leftovers"].([]string), []string{"files"}) {
		t.Fatal(d)
	}
	f.restart()
	r = retireAdmin(f, true, "", "destroy", "ws01", "--keep-home")
	if _, present := r["data"].(row)["leftovers"]; present {
		t.Fatal(r)
	}
	r = retireAdmin(f, false, `{"failStep":"删除用户"}`, "destroy", "ws01", "--delete-home")
	if r["step"] != "删除用户" || r["changed"] != true {
		t.Fatal(r)
	}
	f.restart()
	if rec, ok := f.z.manager.Get("ws01"); !ok || !rec.HomeKept || rec.State != "failed" {
		t.Fatal(rec)
	}
	retireAdmin(f, true, "", "destroy", "ws01", "--delete-home")
	f.create(`{"name":"新工作区"}`, "ws01")
	f.restart()
}

func TestZoneRetireFailureIsolation(t *testing.T) {
	f := collectionStart(t, false)
	_, a := f.pending("ws01", "ws02", "甲的答复")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	f.panel("POST", "/ws04/filelink", `{"on":true}`, 200)
	_, b := f.pending("ws03", "ws04", "乙的答复")
	r := retireAdmin(f, false, `{"failStep":"删除网络"}`, "destroy", "ws01", "--delete-home")
	if r["changed"] != true || r["code"] != 6 || r["step"] != "删除网络" {
		t.Fatal(r)
	}
	f.restart()
	f.status("ws03", "ws04", 1, true)
	if e := f.z.manager.AuthorizeFiles("ws04", "ws03"); e != nil {
		t.Fatal(e)
	}
	c, ok := f.z.manager.Get("ws02")
	if !ok || c.Link.Enabled || c.Link.Paired || c.Xfer.Enabled || c.Xfer.Keyed {
		t.Fatal(c)
	}
	if _, stations, e := f.z.manager.StationInventory("ws01"); e != nil || len(stations) != 0 {
		t.Fatal(stations, e)
	}
	f.reject(zoneInput{Op: "ack", ID: a["id"].(string)})
	r = retireAdmin(f, true, "", "destroy", "ws01", "--delete-home")
	if d := r["data"].(row); d["deleted"] != true || d["homeKept"] != false {
		t.Fatal(d)
	}
	f.restart()
	f.confirm(b)
	f.create(`{"name":"工作丙"}`, "ws01")
	if f.z.manager.ValidTarget("ws02") || f.z.manager.AuthorizeFiles("ws02", "ws01") == nil {
		t.Fatal("authorization crossed allocation boundary")
	}
	f.reject(zoneInput{Op: "use-comm", ID: "ws02"})
	f.status("ws03", "ws04", 0, true)
}

func TestZoneRetireActiveChannel(t *testing.T) {
	f := collectionStart(t, false)
	_, pending := f.pending("ws01", "ws02", "待确认")
	r := retireAdmin(f, false, `{"failStep":"停止服务"}`, "destroy", "ws02", "--keep-home")
	if r["changed"] != true || r["step"] != "停止服务" {
		t.Fatal(r)
	}
	f.restart()
	f.status("ws01", "ws02", 1, false)
	f.reject(zoneInput{Op: "ack", ID: pending["id"].(string)})
	f.send(collectionMsg("after-failure"), "drop")
	retireAdmin(f, true, "", "destroy", "ws02", "--keep-home")
	f.restart()
	f.status("", "", 0, false)
	if _, stations, e := f.z.manager.StationInventory("ws01"); e != nil || len(stations) != 2 {
		t.Fatal(stations, e)
	}
}

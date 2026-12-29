package main

import (
	"encoding/json"
	"slices"
	"testing"

	"wscompute/workspace"
)

func portAdmin(f *collectionFlow, body string, ok bool, args ...string) row {
	f.t.Helper()
	q := &adminInput{Argv: args}
	if body != "" {
		q.Payload = json.RawMessage(body)
	}
	r := f.send(zoneInput{Op: "admin", Admin: q}, "admin")
	if r["ok"] != ok {
		f.t.Fatalf("%v: %#v", args, r)
	}
	return r
}

func TestPortGroupZoneHistory(t *testing.T) {
	f := collectionStart(t, false)
	_, pending := f.pending("ws01", "ws02", "待配对后确认")
	n := len(f.z.history.Events)
	refused := portAdmin(f, "", false, "set-port", "ws01", "6769")
	if refused["code"] != 3 || refused["changed"] != nil || len(f.z.history.Events) != n {
		t.Fatal(refused)
	}
	f.status("ws01", "ws02", 1, true)
	out := portAdmin(f, `{"portGroup":1,"reservedPorts":[7768],"occupiedPorts":[7770],"failID":"ws02","failStep":"生成单元"}`, false, "port-group")
	if out["code"] != 6 || out["changed"] != true || out["step"] != "生成单元" || len(f.z.history.Events) != n+1 {
		t.Fatal(out)
	}
	f.restart()
	w, _ := f.z.manager.Get("ws01")
	c, _ := f.z.manager.Get("ws02")
	if f.z.manager.PortGroup() != 1 || w.Port != 7769 || w.State != "running" || c.Port != 7771 || c.State != "failed" || c.Link.Paired || !c.Link.Enabled || !c.Xfer.Keyed {
		t.Fatal(w, c)
	}
	f.reject(zoneInput{Op: "peek"})
	retry := portAdmin(f, "", true, "port-group")["data"].(workspace.PortMigration)
	if retry.Group != 1 || retry.Changed || len(retry.Moved) != 0 {
		t.Fatal(retry)
	}
	out = portAdmin(f, `{"listenersAfter":[7771]}`, false, "set-port", "ws02", "7771")
	if out["changed"] != true || out["step"] != "端口" {
		t.Fatal(out)
	}
	f.restart()
	view, e := f.z.manager.SetupStatus("ws02")
	if e != nil || view.FailedStep == nil || *view.FailedStep != "端口" {
		t.Fatal(view, e)
	}
	portAdmin(f, "", true, "set-port", "ws02", "7771")
	c, _ = f.z.manager.Get("ws02")
	if c.State != "stopped" || c.Port != 7771 {
		t.Fatal(c)
	}
	portAdmin(f, "", true, "start", "ws02")
	f.status("ws01", "ws02", 1, false)
	if f.send(zoneInput{Op: "status"}, "status")["files"] != true {
		t.Fatal("file grant was lost")
	}
	f.send(collectionMsg("while-unpaired"), "drop")
	portAdmin(f, "", true, "orcalink", "pair", "ws02")
	f.confirm(pending)
	f.restart()
	f.status("ws01", "ws02", 0, true)
}

func TestPortGroupAcrossCommunicationAreas(t *testing.T) {
	f := collectionStart(t, true)
	f.create(`{"name":"工作甲"}`, "ws01")
	f.create(`{"name":"通讯甲","role":"comm","target":"ws01"}`, "ws02")
	f.panel("POST", "/ws02/filelink", `{"on":true}`, 200)
	_, a := f.pending("ws01", "ws02", "甲的回复")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	_, b := f.pending("ws03", "ws04", "乙的回复")
	f.panel("POST", "/ws01/port", `{"port":6775}`, 200)
	f.panel("POST", "/ws04/port", `{"port":6774}`, 200)
	f.restart()
	f.status("ws03", "ws04", 1, true)
	first, _ := f.z.manager.Get("ws02")
	if first.Link.Paired || !first.Link.Enabled || !first.Xfer.Keyed {
		t.Fatal(first)
	}
	f.confirm(b)
	f.panel("POST", "/ws04/stop", "", 200)
	f.panel("POST", "/ws02/start", "", 200)
	f.status("ws01", "ws02", 1, false)
	f.reject(zoneInput{Op: "peek"})
	f.panel("POST", "/ws02/orcalink", `{"on":true}`, 200)
	f.confirm(a)
	out := portAdmin(f, `{"portGroup":2}`, true, "port-group")["data"].(workspace.PortMigration)
	want := []workspace.PortMove{{ID: "ws01", From: 6775, To: 8775}, {ID: "ws02", From: 6769, To: 8769}, {ID: "ws03", From: 6770, To: 8770}, {ID: "ws04", From: 6774, To: 8774}}
	if !slices.Equal(out.Moved, want) {
		t.Fatal(out)
	}
	f.restart()
	for _, id := range []string{"ws02", "ws04"} {
		r, _ := f.z.manager.Get(id)
		if !r.Link.Enabled || r.Link.Paired {
			t.Fatal(r)
		}
	}
	f.status("ws01", "ws02", 0, false)
}

func TestPortGroupCapacityReplay(t *testing.T) {
	f := collectionStart(t, false)
	out := portAdmin(f, `{"portGroup":3,"occupiedPorts":[9768,9769,9770,9771,9772,9773,9774,9775]}`, false, "port-group")
	if out["changed"] != true || out["code"] != 4 {
		t.Fatal(out)
	}
	f.restart()
	if f.z.manager.PortGroup() != 3 || f.z.manager.List()[0].Port != 6768 {
		t.Fatal("lost pending group")
	}
	f.status("ws01", "ws02", 0, true)
	next := portAdmin(f, "", true, "port-group")["data"].(workspace.PortMigration)
	if len(next.Moved) != 2 || next.Group != 3 {
		t.Fatal(next)
	}
	f.status("ws01", "ws02", 0, false)
	f.restart()
}

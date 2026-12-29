package main

import (
	"encoding/json"
	"testing"
	"wscompute/workspace"
)

func TestComputeTierAndSlotLifecycle(t *testing.T) {
	f := collectionStart(t, false)
	use := f.send(collectionMsg("job-a"), "forward")
	act := zoneInput{Op: "act", Task: "自检", ID: use["id"].(string)}
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
	f.reject(act)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["script"]}`, 400)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 409)
	f.reject(act)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
	f.send(act, "completed")
	f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
	f.send(zoneInput{Op: "select", Slot: 2}, "selected")
	f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"compute", "renew", "ws01"}, Payload: json.RawMessage(`{"slot":2,"days":1}`)}}, "admin")
	for range 24 {
		f.send(zoneInput{Op: "advance", Seconds: 3600}, "flushed")
	}
	if _, e := f.z.manager.RouteStation("ws02", "ws01", 2); e == nil {
		t.Fatal("expired slot routed")
	}
	f.restart()
	if _, e := f.z.manager.RouteStation("ws02", "ws01", 2); e == nil {
		t.Fatal("expired after replay")
	}
	f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"compute", "renew", "ws01"}, Payload: json.RawMessage(`{"slot":2,"days":0}`)}}, "admin")
	if _, e := f.z.manager.RouteStation("ws02", "ws01", 2); e != nil {
		t.Fatal(e)
	}
	use = f.send(collectionMsg("job-b"), "forward")
	act.ID = use["id"].(string)
	if got := f.send(act, "completed"); got["slot"] != 2 {
		t.Fatal(got)
	}
	f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
	v := f.panel("POST", "/ws01/compute/disconnect", `{"slot":1}`, 200)["data"].(row)
	if v["paired"] != false || v["stations"].([]row)[1]["paired"] != true || f.z.slots[2] == nil {
		t.Fatal(v)
	}
	f.panel("POST", "/ws01/compute/disconnect", "{}", 200)
	if len(f.z.slots) != 0 {
		t.Fatal("retained disconnected slot")
	}
	f.restart()
}
func TestSimulatedHostCleanup(t *testing.T) {
	f := collectionStart(t, false)
	seed := `{"disk":{"freeMB":3120,"totalMB":8192},"aptBytes":1048576,"workspaces":{"ws01":{"entries":[{"kind":"pip","bytes":1048576}]}}}`
	r := f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"host-clean", "scan"}, Payload: json.RawMessage(seed)}}, "admin")
	if r["ok"] != true {
		t.Fatal(r)
	}
	api := func(method, body string, want int) any {
		t.Helper()
		got := f.send(zoneInput{Op: "panel-api", API: &panelRequest{Method: method, Path: "/api/host/clean", Body: json.RawMessage(body)}}, "panel-api")
		if got["status"] != want {
			t.Fatal(got)
		}
		return got["data"]
	}
	api("POST", `{"items":["apt-cache","apt-cache"]}`, 400)
	api("POST", `{"items":["ws07:caches"]}`, 400)
	if len(api("GET", "", 200).(workspace.HostCleanScan).Items) != 2 {
		t.Fatal(r)
	}
	out := api("POST", `{"items":["apt-cache"]}`, 200).(workspace.HostCleanRun)
	if *out.After.FreeMB != 3121 || *out.Before.FreeMB != 3120 {
		t.Fatal(out)
	}
	f.restart()
	if len(api("GET", "", 200).(workspace.HostCleanScan).Items) != 1 {
		t.Fatal("lost inventory")
	}
	f.panel("POST", "/ws01/destroy", `{"name":"工作区 1","deleteHome":true}`, 200)
	f.create(`{"name":"空白"}`, "ws01")
	if len(api("GET", "", 200).(workspace.HostCleanScan).Items) != 0 {
		t.Fatal("retired inventory reused")
	}
}

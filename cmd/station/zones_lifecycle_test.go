package main

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"wscompute/workspace"
)

func TestObservedLifecycleReplay(t *testing.T) {
	ctx := context.Background()
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	defer z.close()
	z.history = &zoneHistory{Version: 1, Epoch: z.now}
	event := func(q zoneInput) row {
		t.Helper()
		v, err := z.event(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	admin := func(verb, raw string) row {
		return event(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{verb, "ws01"}, Payload: json.RawMessage(raw)}})
	}
	status := func() row {
		return event(zoneInput{Op: "panel-api", API: &panelRequest{Method: "GET", Path: "/api/workspaces/ws01"}})["data"].(row)
	}
	if stopped := admin("stop", ""); stopped["ok"] != true || z.ingressReady() {
		t.Fatal(stopped)
	}
	failed := admin("start", `{"failAt":"enable"}`)
	if failed["ok"] != false || failed["changed"] != true || failed["code"] != 6 || z.ingressReady() {
		t.Fatal(failed)
	}
	a := status()
	if a["state"] != "failed" || a["derivedState"] != "running" || a["serviceLive"] != true {
		t.Fatal(a)
	}
	if v := admin("status", "")["data"].(workspace.LifecycleView); v.FailedStep == nil || *v.FailedStep != "启用单元" {
		t.Fatal(v)
	}
	if v := admin("start", `{"firewallFailed":true}`); v["ok"] != false || v["changed"] != nil {
		t.Fatal(v)
	}
	if !reflect.DeepEqual(a, status()) || len(z.history.Events) != 2 {
		t.Fatal("read or admission failure changed state")
	}
	snapshot, err := z.history.checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := restoreZones(ctx, snapshot["snapshot"].([]byte))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.close()
	z = restored
	if z.ingressReady() || !reflect.DeepEqual(a, status()) {
		t.Fatal("partial startup was not restored")
	}
	ok := event(zoneInput{Op: "panel-api", API: &panelRequest{Method: "POST", Path: "/api/workspaces/ws01/start"}})
	if ok["ok"] != true || !z.ingressReady() {
		t.Fatal(ok)
	}
	if v := admin("status", "")["data"].(workspace.LifecycleView); v.FailedStep != nil || v.State != "running" || !v.Lifecycle.Enabled {
		t.Fatal(v)
	}
}

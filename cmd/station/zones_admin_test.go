package main

import (
	"context"
	"encoding/json"
	"testing"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

func TestZoneOperatorLifecycle(t *testing.T) {
	z, e := newZones()
	if e != nil {
		t.Fatal(e)
	}
	defer z.close()
	ctx := context.Background()
	z.history = &zoneHistory{Version: 1, Epoch: z.now.UTC()}
	z.now = z.history.Epoch
	call := func(code int, payload string, args ...string) any {
		t.Helper()
		r, e := z.event(ctx, zoneInput{Op: "admin", Admin: &adminInput{Argv: args, Payload: json.RawMessage(payload)}})
		if e != nil || r["action"] != "admin" || r["ok"] != (code == 0) || code != 0 && r["code"] != code {
			t.Fatalf("%v %v %v", args, r, e)
		}
		return r["data"]
	}
	call(2, "", "set-port", "ws11", "bad")
	call(7, "", "status", "ws08")
	call(0, "", "fw-compat")
	call(0, "", "orca-runtime", "status")
	call(2, `{"unknown":true}`, "allocate")
	call(2, `{"ignored":true}`, "stop", "ws01")
	if len(z.history.Events) > 0 {
		t.Fatal("rejected requests entered the transcript")
	}
	if _, e = z.event(ctx, zoneInput{Op: "message", Admin: &adminInput{Argv: []string{"status", "ws01"}}}); e == nil {
		t.Fatal("mixed inputs")
	}
	allocation := call(0, `{"role":"work"}`, "allocate").(workspace.Record)
	if allocation.ID != "ws03" || allocation.State != "allocating" {
		t.Fatal(allocation)
	}
	call(5, "", "start", allocation.ID)
	call(0, "", "provision", allocation.ID)
	call(0, `{"cpus":4,"memoryMB":7168}`, "set-resources", allocation.ID)
	if ws := call(0, "", "status", allocation.ID).(workspace.Record); ws.CPUs != 4 || ws.MemoryMB != 7168 || ws.State != "stopped" {
		t.Fatal(ws)
	}
	call(0, "", "stop", "ws01")
	if z.ingressReady() {
		t.Fatal("stopped work can receive")
	}
	if n := call(0, "", "host-status").(workspace.HostStatusReport).Capacity; n.Running != 0 || n.SharedRunning != 1 {
		t.Fatal(n)
	}
	call(0, "", "start", "ws01")
	call(0, "", "set-port", "ws01", "6771")
	if z.ingressReady() {
		t.Fatal("stale conversation link")
	}
	call(0, "", "orcalink", "remove", "ws02")
	call(3, "", "orcalink", "pair", "ws02")
	call(0, "", "orcalink", "add", "ws02")
	call(0, "", "orcalink", "pair", "ws02")
	call(0, "", "filelink", "remove", "ws02")
	call(3, "", "filelink", "key", "ws02")
	call(0, "", "filelink", "add", "ws02")
	if !z.ingressReady() || z.manager.AuthorizeFiles("ws02", "ws01") == nil {
		t.Fatal("independent grants")
	}
	call(0, "", "filelink", "key", "ws02")
	if z.manager.AuthorizeFiles("ws02", "ws01") != nil {
		t.Fatal("file channel")
	}
	call(0, "", "set-component", "ws02", "desktop", "off")
	r, e := z.event(ctx, zoneInput{Op: "message", Message: &wxbridge.Event{ID: "m", Side: "L", Title: "主控", Text: "/暂停"}})
	if e != nil || r["action"] != "drop" || r["reason"] != "unavailable" {
		t.Fatal(r, e)
	}
	call(0, "", "set-component", "ws02", "desktop", "on")
	call(0, "", "wxbridge-mode", "ws02", "manual")
	if call(0, "", "wxbridge-status", "ws02").(row)["mode"] != "auto" {
		t.Fatal("mode changed without a poll")
	}
	if v, err := z.event(ctx, zoneInput{Op: "mode-poll"}); err != nil || v["result"] != "applied" {
		t.Fatal(v, err)
	}
	if call(0, "", "wxbridge-status", "ws02").(row)["mode"] != "manual" {
		t.Fatal("expected manual")
	}
	call(0, `{"mode":"multi","labels":{"1":"电脑"}}`, "compute", "stations", "ws01")
	if row := call(0, "", "compute", "status", "ws01").(workspace.ComputeStatus); row.Stations[0].Label != "电脑" {
		t.Fatal(row)
	}
	call(0, `{"contacts":[{"name":"甲"}]}`, "set-contacts", "ws02")
	snap, e := z.history.checkpoint()
	if e != nil {
		t.Fatal(e)
	}
	restored, e := restoreZones(ctx, snap["snapshot"].([]byte))
	if e != nil {
		t.Fatal(e)
	}
	defer restored.close()
	if !restored.ingressReady() || restored.wechat.Mode() != "manual" || restored.stationMode != "multi" || restored.roster != z.roster {
		t.Fatal("lost admin changes")
	}
}

package main

import (
	"context"
	"encoding/json"
	"testing"
	"wscompute/workspace"
)

func TestZoneResourceStatusIsTransient(t *testing.T) {
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	defer z.close()
	z.history = &zoneHistory{Version: 1, Epoch: z.now.UTC()}
	z.now = z.history.Epoch
	const observation = `{"current":"2097153","high":"max","pressure":"full avg10=0.01 avg60=0.07 avg300=2.10 total=512"}`
	query := func(payload string, ok bool) row {
		t.Helper()
		v, err := z.event(context.Background(), zoneInput{Op: "admin", Admin: &adminInput{
			Argv: []string{"status", "ws01"}, Payload: json.RawMessage(payload),
		}})
		if err != nil || v["ok"] != ok || len(z.history.Events) != 0 {
			t.Fatal(v, err)
		}
		return v
	}
	s := query(observation, true)["data"].(workspace.ResourceStatus)
	if s.MemoryNow == nil || s.MemoryNow.UsedMB != 2 || s.MemoryNow.HighMB != nil || s.MemoryNow.FullAvg60 != .07 {
		t.Fatal(s)
	}
	if next := query(`{"high":"max"}`, true)["data"].(workspace.ResourceStatus); next.MemoryNow != nil {
		t.Fatal(next)
	}
	query(`{"path":"not-a-file"}`, false)
	b, _ := json.Marshal(query("", true)["data"])
	var obj map[string]json.RawMessage
	if json.Unmarshal(b, &obj) != nil || obj["memoryNow"] != nil {
		t.Fatal(string(b))
	}
}

func TestZoneResourcePanelRejections(t *testing.T) {
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	defer z.close()
	call := func(payload string, status int, code string) {
		t.Helper()
		v := z.panelAPI(&panelRequest{Method: "POST", Path: "/api/workspaces/ws01/resources", Body: json.RawMessage(payload)})
		if v["status"] != status || code != "" && (v["code"] != code || v["completed"] != 0) {
			t.Fatal(v)
		}
	}
	const valid = `{"cpus":4,"memoryMB":4097}`
	call(valid, 409, "PRECONDITION")
	if s := z.admin(&adminInput{Argv: []string{"stop", "ws01"}}); s["ok"] != true {
		t.Fatal(s)
	}
	call(`{"cpus":1}`, 400, "BAD_REQUEST")
	call(`{"cpus":9,"memoryMB":4096}`, 409, "PRECONDITION")
	call(valid, 200, "")
	call(valid, 409, "PRECONDITION")
	if rec, _ := z.manager.Get("ws01"); rec.CPUs != 4 || rec.MemoryMB != 4097 || rec.State != "stopped" {
		t.Fatal(rec)
	}
}

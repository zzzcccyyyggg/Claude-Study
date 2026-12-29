package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestZonePanelAPI(t *testing.T) {
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	defer z.close()
	ctx := context.Background()
	post := func(tail string, body string, status, n int) {
		t.Helper()
		r, err := z.event(ctx, zoneInput{Op: "panel-api", API: &panelRequest{Method: "POST", Path: "/api/workspaces/" + tail, Body: json.RawMessage(body)}})
		if err != nil || r["status"] != status || r["completed"] != n || r["ok"] != (status == 200) {
			t.Fatalf("%s: %v %v", tail, r, err)
		}
	}
	const on = `{"on":true}`
	const off = `{"on":false}`
	post("ws02/orcalink", `{"on":"true"}`, 400, 0)
	post("ws04/orcalink", on, 404, 0)
	post("ws01/orcalink", on, 409, 0)
	post("ws02/compute/mode", `{"mode":"multi"}`, 409, 0)
	post("ws02/orcalink", off, 200, 1)
	post("ws01/stop", "", 200, 1)
	post("ws01/compute/mode", `{"mode":"multi"}`, 200, 2)
	if z.stationMode != "multi" {
		t.Fatal("status failure discarded the saved mode")
	}
	post("ws02/orcalink", on, 409, 0)
	rec, _ := z.manager.Get(z.comm)
	if rec.Link.Enabled {
		t.Fatal("changed link despite stopped target")
	}
	post("ws01/start", "", 200, 1)
	post("ws02/orcalink", on, 200, 2)
	view := z.panelAPI(&panelRequest{Method: "GET", Path: "/api/workspaces/ws01/compute"})
	if view["ok"] != true {
		t.Fatal(view)
	}
	data := view["data"].(row)
	if data["mode"] != "multi" || data["online"] != true || len(data["stations"].([]row)) != 3 || data["stations"].([]row)[2]["paired"] != false {
		t.Fatal(data)
	}
	if !z.ingressReady() {
		t.Fatal("link wasn't paired")
	}
	post("ws01/compute/mode", `{"mode":"multi"}`, 200, 2)
	if _, e := z.manager.SelectStation(z.work, 2); e != nil {
		t.Fatal(e)
	}
	post("ws02/filelink", off, 200, 1)
	post("ws01/components", `{"component":"files","on":false}`, 200, 1)
	post("ws02/filelink", on, 409, 0)
	post("ws01/components", `{"component":"files","on":true}`, 200, 1)
	post("ws02/filelink", on, 200, 2)
	if z.manager.AuthorizeFiles(z.comm, z.work) != nil {
		t.Fatal("incomplete file channel")
	}
	post("ws02/components", `{"component":"desktop","on":false}`, 200, 1)
	post("ws02/components", `{"component":"rdp","on":true}`, 409, 0)
}

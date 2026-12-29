package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"wscompute/workspace"
)

func TestPanelAccessViews(t *testing.T) {
	p := emptyPanelFixture(t)
	w, e := p.z.manager.Create(workspace.CreateRequest{})
	if e != nil {
		t.Fatal(e)
	}
	get := func(path string, want int) row {
		t.Helper()
		resp := panelRecord(t, p, panelFixtureRequest(t, "GET", "/api/"+path, ""), want)
		var data row
		if json.Unmarshal(resp.Body.Bytes(), &data) != nil {
			t.Fatal(resp.Body)
		}
		if want == 200 && (data["preview"] != true || data["redacted"] != true || resp.Header().Get("Content-Disposition") != "") {
			t.Fatal(data)
		}
		for _, k := range []string{"command", "password", "host", "sshPort", "script"} {
			if _, ok := data[k]; ok {
				t.Fatal(data)
			}
		}
		return data
	}
	get("server-address", 200)
	get("client-script?kind=bad", 400)
	get("client-script?kind=ps1&kind=pl", 400)
	for _, kind := range []string{"ps1", "cmd", "pl", "command"} {
		if data := get("client-script?kind="+kind, 200); data["name"] != "ws-connect."+kind || data["kind"] != kind {
			t.Fatal(data)
		}
	}
	get("workspaces/ws08/tunnel", 404)
	get("workspaces/ws00/rdp-tunnel", 400)
	if get("workspaces/ws01/tunnel", 200)["port"] != float64(w.Port) {
		t.Fatal("entry")
	}
	get("workspaces/ws01/rdp-tunnel", 409)
	get("workspaces/ws01/novnc-tunnel", 409)
	check := func(code int) {
		r := panelRecord(t, p, panelFixtureRequest(t, "POST", "/api/workspaces/ws01/rdp-password", "{}"), code)
		if code == 200 && (!strings.Contains(r.Body.String(), `"available":true`) || strings.Contains(r.Body.String(), "password")) {
			t.Fatal(r.Body)
		}
	}
	check(500)
	if _, e = p.z.manager.Setup(w.ID, workspace.SetupInput{}); e != nil {
		t.Fatal(e)
	}
	if get("workspaces/ws01/rdp-tunnel", 200)["port"] != 33890.0 || get("workspaces/ws01/novnc-tunnel", 200)["port"] != 35890.0 {
		t.Fatal("desktop port")
	}
	check(200)
	panelRecord(t, p, panelFixtureRequest(t, "POST", "/api/workspaces/ws01/rdp-password", `{"observed":"available"}`), 400)
	if _, e = p.z.retire(w.ID, true); e != nil {
		t.Fatal(e)
	}
	check(404)
}

func TestZoneAccessAndXferQuota(t *testing.T) {
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	defer z.close()
	z.history = &zoneHistory{Version: 1, Epoch: z.now}
	call := func(code int, body string, argv ...string) any {
		t.Helper()
		r, e := z.event(t.Context(), zoneInput{Op: "admin", Admin: &adminInput{Argv: argv, Payload: json.RawMessage(body)}})
		if e != nil || r["ok"] != (code == 0) || code != 0 && r["code"] != code {
			t.Fatalf("%v: %v %v", argv, r, e)
		}
		return r["data"]
	}
	for _, state := range []string{"missing", "not-ours", "unreadable", "format"} {
		call(6, fmt.Sprintf(`{"observed":%q}`, state), "rdp-password", "ws01")
	}
	call(0, "", "rdp-password", "ws01")
	for _, bad := range []string{"", `{"fixture":0}`, `{"fixture":100}`, `{"fixture":null}`, `{"fixture":"abc"}`, `{"fixture":1,"fixture":1}`} {
		call(2, bad, "set-sshkey", "ws01")
	}
	if len(z.history.Events) != 0 {
		t.Fatal("reads or rejected writes entered history")
	}
	call(0, "", "filelink", "remove", "ws02")
	for n := 1; n <= 5; n++ {
		call(0, fmt.Sprintf(`{"fixture":%d}`, n), "set-sshkey", "ws01")
	}
	call(0, `{"fixture":1}`, "set-sshkey", "ws01")
	call(0, "", "filelink", "add", "ws02")
	call(3, "", "filelink", "key", "ws02")
	if z.manager.AuthorizeFiles("ws02", "ws01") == nil {
		t.Fatal("file access granted above quota")
	}
	call(0, `{"fixture":3}`, "clear-sshkey", "ws01")
	call(0, "", "filelink", "key", "ws02")
	call(3, `{"fixture":6}`, "set-sshkey", "ws01")
	r := call(0, "", "clear-sshkey", "ws01").(workspace.GrantChange)
	if r.Keys != 1 || r.Removed == nil || *r.Removed != 4 {
		t.Fatal(r)
	}
	saved, e := z.history.checkpoint()
	if e != nil {
		t.Fatal(e)
	}
	other, e := restoreZones(t.Context(), saved["snapshot"].([]byte))
	if e != nil {
		t.Fatal(e)
	}
	defer other.close()
	files, e := other.manager.FilesInfo("ws01")
	if e != nil || len(files.Files.Keys) != 1 || files.Files.Keys[0].Comment != "xfer-ws02" || other.manager.AuthorizeFiles("ws02", "ws01") != nil {
		t.Fatal(files, e)
	}
}

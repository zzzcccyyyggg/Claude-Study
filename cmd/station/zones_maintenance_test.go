package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"wscompute/proto"
	"wscompute/workspace"
)

func TestWorkspaceRegionRoundTrip(t *testing.T) {
	f := collectionStart(t, true)
	a := f.create(`{"name":"研发","identity":{"timezone":"Asia/Shanghai","locale":"zh_CN.UTF-8","screen":"1440x900"}}`, "ws01")
	if a["identity"].(workspace.LocaleSummary).Screen != "1440x900" {
		t.Fatal(a)
	}
	f.create(`{"name":"联络","role":"comm","target":"ws01","identity":{"timezone":"Asia/Tokyo","locale":"ja_JP.UTF-8"}}`, "ws02")
	table := []workspace.Station{{Slot: 1, Online: true, Label: "工位一"}, {Slot: 2, Online: true, Label: "工位二"}}
	f.send(zoneInput{Op: "stations", ID: "ws01", Mode: "multi", Stations: &table}, "stations")
	execute := func(id string, slot int, want proto.WorkspaceRegion) {
		t.Helper()
		q := collectionMsg(id)
		q.Message.Text = "工作区设置 " + id
		msg := f.send(q, "forward")
		out := f.send(zoneInput{Op: "act", ID: msg["id"].(string), Slot: slot, Task: "自检"}, "completed")
		if out["region"] != want || f.z.slots[slot].region != want {
			t.Fatal(out)
		}
		f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
	}
	zh := proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"}
	execute("first", 1, zh)
	execute("second", 2, zh)
	first := f.z.slots[1]
	f.panel("POST", "/ws01/identity/clear", "{}", 409)
	f.panel("POST", "/ws01/stop", "{}", 200)
	f.panel("POST", "/ws01/identity", `{"timezone":"Europe/London"}`, 200)
	f.panel("POST", "/ws01/start", "{}", 200)
	execute("changed", 1, proto.WorkspaceRegion{Timezone: "Europe/London", Locale: "zh_CN.UTF-8"})
	if f.z.slots[1] != first || f.z.slots[2].region != zh {
		t.Fatal("unrelated slot changed")
	}
	f.restart()
	if len(f.z.slots) != 0 {
		t.Fatal("replay reopened station")
	}
	f.panel("POST", "/ws01/stop", "{}", 200)
	f.panel("POST", "/ws01/identity/clear", "{}", 200)
	f.panel("POST", "/ws01/start", "{}", 200)
	execute("clear", 2, proto.WorkspaceRegion{Timezone: "America/Los_Angeles", Locale: "C.UTF-8"})
	f.restart()
}

func TestOperatorAccessIsSeparateFromChannels(t *testing.T) {
	f := collectionStart(t, false)
	f.panel("POST", "/ws02/orcalink", `{"on":false}`, 200)
	f.panel("POST", "/ws02/filelink", `{"on":false}`, 200)
	n := len(f.z.history.Events)
	link := f.panel("GET", "/ws01/link", "", 200)
	pair := f.panel("POST", "/ws01/pairing", "{}", 200)
	for _, v := range []row{link, pair} {
		if v["completed"] != 2 || !v["data"].(workspace.AccessView).Pairing {
			t.Fatal(v)
		}
		b, _ := json.Marshal(v)
		for _, private := range []string{"deviceToken", "offline-fixture", "publicKey", "//"} {
			if strings.Contains(string(b), private) {
				t.Fatal("private material in response")
			}
		}
	}
	f.status("ws01", "ws02", 0, false)
	if n != len(f.z.history.Events) {
		t.Fatal("observations recorded")
	}
	f.panel("POST", "/ws01/stop", "{}", 200)
	f.panel("GET", "/ws01/link", "", 409)
	f.panel("POST", "/ws01/pairing", "{}", 409)
	f.panel("GET", "/ws08/link", "", 404)
	f.panel("POST", "/ws08/pairing", "{}", 404)
	f.restart()
}
func TestMaintenanceRecovery(t *testing.T) {
	f := collectionStart(t, false)
	_, reply := f.pending("ws01", "ws02", "检查后再确认")
	src := `{"installed":"1.4.249","latest":"1.4.297","sha256":"` + strings.Repeat("a", 64) + `"}`
	runtime := func(action, body string, want bool) row {
		t.Helper()
		value := f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"orca-runtime", action}, Payload: json.RawMessage(body)}}, "admin")
		if value["ok"] != want {
			t.Fatal(action, value)
		}
		return value
	}
	runtime("status", src, true)
	update := f.send(zoneInput{Op: "panel-api", API: &panelRequest{Path: "/api/orca-runtime/update", Method: "POST"}}, "panel-api")
	if !reflect.DeepEqual(update["data"], row{"started": true, "to": "1.4.297", "restart": []string{"ws01", "ws02"}}) {
		t.Fatal(update)
	}
	failure := runtime("run", `{"units":{"ws02":{"resumeFailed":true}}}`, false)
	if failure["changed"] != true {
		t.Fatal(failure)
	}
	f.restart()
	if f.z.ingressReady() {
		t.Fatal("runtime down")
	}
	f.reject(zoneInput{Op: "peek"})
	f.reject(zoneInput{Op: "ack", ID: reply["id"].(string)})
	f.send(collectionMsg("during"), "drop")
	f.send(zoneInput{Op: "zone-stop", Zone: "comm"}, "zone-stopped")
	f.send(zoneInput{Op: "zone-start", Zone: "comm"}, "zone-started")
	f.confirm(reply)
	f.restart()
	f.status("ws01", "ws02", 0, true)
}

func TestPanelSettingsValidationAndReuse(t *testing.T) {
	f := collectionStart(t, true)
	for _, body := range []string{`{"timezone":"../data"}`, `{"locale":"中文"}`, `{"screen":"3841x2160"}`, `{"extra":true}`} {
		f.panel("POST", "", `{"name":"非法","identity":`+body+"}", 400)
	}
	f.create(`{"name":"甲"}`, "ws01")
	for _, body := range []string{`{"ports":[6768]}`, `{"ports":[8080,8080]}`, `{"ports":[8123],"names":{"8123":"甲","8123":"乙"}}`, `{"ports":[],"ports":[]}`} {
		f.panel("POST", "/ws01/open-ports", body, 400)
	}
	f.panel("POST", "/ws01/open-ports", `{"ports":[8123],"names":{"8123":"设计"}}`, 200)
	f.panel("POST", "/ws01/destroy", `{"name":"甲","deleteHome":true}`, 200)
	f.create(`{"name":"乙"}`, "ws01")
	f.restart()
	if got := f.detail("ws01"); got["identity"] != nil || len(got["openPorts"].([]int)) != 0 {
		t.Fatal("old settings")
	}
}

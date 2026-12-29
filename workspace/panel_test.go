package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestPanelAPIEvents(t *testing.T) {
	// Use the outer offline event spelling without depending on cmd/station.
	type event struct {
		Op  string `json:"op"`
		API struct {
			Method string          `json:"method"`
			Path   string          `json:"path"`
			Body   json.RawMessage `json:"body"`
		} `json:"api"`
	}
	for _, tc := range []struct {
		packet string
		steps  []PanelStep
	}{
		{`{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws02/orcalink","body":{"on":true}}}`,
			[]PanelStep{{Argv: []string{"orcalink", "add", "ws02"}}, {Argv: []string{"orcalink", "pair", "ws02"}}}},
		{`{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws02/filelink","body":{"on":true}}}`,
			[]PanelStep{{Argv: []string{"filelink", "add", "ws02"}}, {Argv: []string{"filelink", "key", "ws02"}}}},
		{`{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws01/compute/mode","body":{"mode":"multi"}}}`,
			[]PanelStep{{Argv: []string{"compute", "stations", "ws01"}, Payload: json.RawMessage(`{"mode":"multi"}`)}, {Argv: []string{"compute", "status", "ws01"}}}},
		{`{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws01/compute"}}`,
			[]PanelStep{{Argv: []string{"compute", "status", "ws01"}}}},
	} {
		var q event
		if err := json.Unmarshal([]byte(tc.packet), &q); err != nil || q.Op != "panel-api" {
			t.Fatal(err)
		}
		got, err := PlanPanel(q.API.Method, q.API.Path, q.API.Body)
		if err != nil || !reflect.DeepEqual(got, tc.steps) {
			t.Fatal(q.API.Path, got, err)
		}
		clear(q.API.Body)
		if !reflect.DeepEqual(got, tc.steps) {
			t.Fatal("plan retained input bytes")
		}
		for _, s := range got {
			if _, err = ParseCommand(s.Argv); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestPanelSingleSteps(t *testing.T) {
	for _, tc := range []struct {
		method, path, body string
		argv               []string
		payload            string
	}{
		{"GET", "/api/host", "", []string{"host-status"}, ""},
		{"GET", "/api/workspaces/ws08", "", []string{"status", "ws08"}, ""},
		{"POST", "/api/workspaces/ws01/start", "", []string{"start", "ws01"}, ""},
		{"POST", "/api/workspaces/ws01/stop", `{}`, []string{"stop", "ws01"}, ""},
		{"POST", "/api/workspaces/ws01/provision", `{"unused":1}`, []string{"provision", "ws01"}, ""},
		{"POST", "/api/workspaces/ws02/components", `{"on":false,"component":"wxbridge"}`, []string{"set-component", "ws02", "wxbridge", "off"}, ""},
		{"POST", "/api/workspaces/ws01/components", `{"component":"desktop","on":true}`, []string{"set-component", "ws01", "desktop", "on"}, ""},
		{"POST", "/api/workspaces/ws02/wxbridge-mode", `{"mode":"manual"}`, []string{"wxbridge-mode", "ws02", "manual"}, ""},
		{"POST", "/api/workspaces/ws02/orcalink", `{"on":false}`, []string{"orcalink", "remove", "ws02"}, ""},
		{"POST", "/api/workspaces/ws02/filelink", `{"on":false}`, []string{"filelink", "remove", "ws02"}, ""},
		{"POST", "/api/workspaces/ws01/port", `{"port":"7775"}`, []string{"set-port", "ws01", "7775"}, ""},
		{"POST", "/api/workspaces/ws01/port", `{"port":6.768e3,"another":true}`, []string{"set-port", "ws01", "6768"}, ""},
		{"POST", "/api/workspaces/ws01/resources", `{"memoryMB":4096.0,"cpus":2e0}`, []string{"set-resources", "ws01"}, `{"cpus":2,"memoryMB":4096}`},
		{"POST", "/api/workspaces/ws01/resources", `{"cpus":1024,"memoryMB":16777216}`, []string{"set-resources", "ws01"}, `{"cpus":1024,"memoryMB":16777216}`},
		{"POST", "/api/workspaces/ws01/resources", `{"cpus":1,"memoryMB":1}`, []string{"set-resources", "ws01"}, `{"cpus":1,"memoryMB":1}`},
		{"POST", "/api/workspaces/ws02/contacts", `{"contacts":[{"name":"来客","model":null,"effort":""}],"groups":[]}`, []string{"set-contacts", "ws02"}, `{"contacts":[{"name":"来客","agent":"claude"}]}`},
		{"POST", "/api/workspaces/ws02/contacts", `{"groups":[{"self":"助手","members":["甲","乙"],"name":"群","agent":"codex","effort":"ultra"}],"contacts":[{"name":"来客","model":"demo-2"}]}`, []string{"set-contacts", "ws02"}, `{"contacts":[{"name":"来客","agent":"claude","model":"demo-2"}],"groups":[{"name":"群","self":"助手","members":["甲","乙"],"agent":"codex","effort":"ultra"}]}`},
	} {
		raw := []byte(tc.body)
		got, err := PlanPanel(tc.method, tc.path, raw)
		if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].Argv, tc.argv) || string(got[0].Payload) != tc.payload || string(raw) != tc.body {
			t.Fatalf("%s %s: %#v %v", tc.method, tc.path, got, err)
		}
	}
}

func TestPanelRejectsInvalidBody(t *testing.T) {
	for route, bodies := range map[string][]string{
		"components":    {`{"component":"rdp"}`, `{"component":"rdp","on":"on"}`, `{"component":"rdp","on":0}`, `{"component":"other","on":true}`, `{"component":"files","on":true,"x":0}`},
		"wxbridge-mode": {`{"mode":"multi"}`, `{"mode":"AUTO"}`, `{"mode":null}`, `{"Mode":"auto"}`},
		"orcalink":      {`{"on":true,"target":"ws03"}`, `{"on":true,"on":false}`, `{"on":"true"}`},
		"filelink":      {`{"on":null}`, `{"on":true,"slot":1}`},
		"compute/mode":  {`{"mode":"manual"}`, `{"mode":"multi","labels":{"2":"二号"}}`, `{"labels":{}}`, `{"mode":null}`},
		"resources":     {`{"cpus":1}`, `{"cpus":0,"memoryMB":4096}`, `{"cpus":1025,"memoryMB":1}`, `{"cpus":"2","memoryMB":4096}`, `{"cpus":1.5,"memoryMB":1}`, `{"cpus":1,"memoryMB":16777217}`, `{"cpus":1,"memoryMB":0}`},
		"port":          {`{"port":null}`, `{"port":"06768"}`, `{"port":6767}`, `{"port":6776}`, `{"port":7768.5}`, `{"port":"６７６８"}`, `{"port":6768,"p\u006frt":6770}`},
		"contacts":      {`{"contacts":[]}`, `{"contacts":[{"name":"甲","agent":null}]}`, `{"contacts":[{"name":"甲","other":false}]}`, `{"contacts":[{"name":"甲","effort":"ultra"}]}`, `{"contacts":[{"name":"甲(3)"}]}`, `{"contacts":[{"name":"a"},{"name":"A"}]}`, `{"contacts":[{"name":"甲"}],"groups":[{"name":"甲","self":"助手","members":["乙"]}]}`, `{"contacts":[{"name":"甲"}],"groups":[{"name":"群","self":"助手","members":["乙","乙"]}]}`, `{"contacts":[{"name":"甲","name":"乙"}]}`},
	} {
		for _, body := range append(bodies, "", `null`, `{}`, `[]`, `false`, `{} {}`, `{"bad"`) {
			plan, err := PlanPanel("POST", "/api/workspaces/ws01/"+route, json.RawMessage(body))
			if plan != nil || !errors.Is(err, ErrInvalid) {
				t.Fatalf("%s %q: %#v %v", route, body, plan, err)
			}
		}
	}
}

func TestPanelRouteBoundary(t *testing.T) {
	for _, path := range []string{"/api/workspaces/ws00/start", "/api/workspaces/WS01/start", "/api/workspaces/ws09/start", "/api/workspaces/%77s01/start", "/api/workspaces/ws01/compute/stations", "/api/workspaces/ws01/start/", "/api/workspaces/ws01/start?extra", "/api/workspaces/ws01/destroy", "/api/workspaces/ws01/link", "/api/workspaces/ws01/pairing/invalid", "/api/workspaces/ws01/rdp-password/invalid", "/api/host", "other"} {
		if plan, err := PlanPanel("POST", path, nil); err == nil || plan != nil {
			t.Fatal("unexpected route", path)
		}
	}
	for _, method := range []string{"GET", "post", "PUT", "DELETE", ""} {
		if plan, err := PlanPanel(method, "/api/workspaces/ws01/start", nil); err != ErrNotFound || plan != nil {
			t.Fatal(method, plan, err)
		}
	}
	route := "/api/workspaces/ws02/filelink"
	raw := []byte(`{"on":true}` + strings.Repeat(" ", 4096-len(`{"on":true}`)))
	if _, err := PlanPanel("POST", route, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanPanel("POST", route, append(bytes.Clone(raw), ' ')); err != ErrInvalid {
		t.Fatal("accepted oversized body")
	}
}

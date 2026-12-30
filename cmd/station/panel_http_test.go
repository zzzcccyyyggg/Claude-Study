package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"wscompute/workspace"
)

const (
	panelFixtureHost    = "127.0.0.1:51491"
	panelCollectionPath = "/api/workspaces"
	panelEventPath      = "/lab/event"
)

func emptyPanelFixture(t *testing.T) *localPanel {
	t.Helper()
	p := &localPanel{host: panelFixtureHost, z: newZoneHost(workspace.New())}
	t.Cleanup(p.z.close)
	return p
}

func panelFixtureRequest(t *testing.T, method, target, body string) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	r.Host = panelFixtureHost
	r.Header.Set("X-Local-Panel", "1")
	if method == "POST" {
		r.Header.Set("Origin", "http://"+panelFixtureHost)
		r.Header.Set("Content-Type", "application/json")
	}
	return r
}

func panelRecord(t *testing.T, p *localPanel, r *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, r)
	if rec.Code != want {
		t.Fatalf("%s %s: status %d, want %d: %.240s", r.Method, r.URL, rec.Code, want, rec.Body.String())
	}
	h := rec.Header()
	if h.Get("Cache-Control") != "no-store" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "no-referrer" || h.Get("X-Frame-Options") != "DENY" || h.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected response headers: %v", h)
	}
	for _, rule := range []string{"default-src 'none'", "connect-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(h.Get("Content-Security-Policy"), rule) {
			t.Fatalf("CSP lacks %q", rule)
		}
	}
	return rec
}

func panelJSON(t *testing.T, p *localPanel, r *http.Request, want int, code string, out any) {
	t.Helper()
	rec := panelRecord(t, p, r, want)
	if rec.Header().Get("Content-Type") != "application/json; charset=utf-8" || !json.Valid(rec.Body.Bytes()) {
		t.Fatalf("expected one JSON response: %.240s", rec.Body.String())
	}
	if code != "" {
		var rejection struct{ Error struct{ Code string } }
		if err := json.Unmarshal(rec.Body.Bytes(), &rejection); err != nil || rejection.Error.Code != code {
			t.Fatalf("expected rejection %s, got %.240s", code, rec.Body.String())
		}
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
	}
}

func TestPanelHTTPOriginAndHost(t *testing.T) {
	p := emptyPanelFixture(t)
	for _, tc := range []struct{ method, key, value string }{
		{"GET", "X-Local-Panel", ""},
		{"GET", "X-Local-Panel", "0"},
		{"POST", "X-Local-Panel", ""},
		{"POST", "Origin", ""},
		{"POST", "Origin", "null"},
		{"POST", "Origin", "https://" + panelFixtureHost},
		{"POST", "Origin", "http://127.0.0.1:51492"},
		{"POST", "Origin", "http://external.invalid"},
		{"POST", "Content-Type", "text/plain"},
		{"POST", "Content-Type", ""},
	} {
		r := panelFixtureRequest(t, tc.method, panelCollectionPath, `{"name":"不应创建"}`)
		if tc.value == "" {
			r.Header.Del(tc.key)
		} else {
			r.Header.Set(tc.key, tc.value)
		}
		panelJSON(t, p, r, 403, "LOCAL_REQUEST_REQUIRED", nil)
	}
	for _, host := range []string{"external.invalid:51491", "localhost:51491", "127.0.0.1:51492", ""} {
		r := panelFixtureRequest(t, "POST", panelCollectionPath, `{"name":"不应创建"}`)
		r.Host = host
		r.Header.Set("Origin", "http://"+host)
		panelRecord(t, p, r, 403)
	}
	for _, target := range []string{"/api/workspaces?x=1", "/api/%77orkspaces", "http://" + panelFixtureHost + panelCollectionPath} {
		panelRecord(t, p, panelFixtureRequest(t, "POST", target, `{"name":"不应创建"}`), 403)
	}
	if n := len(p.z.manager.List()); n != 0 {
		t.Fatalf("rejected request created %d workspaces", n)
	}
}

func TestPanelHTTPReadOrigin(t *testing.T) {
	p := emptyPanelFixture(t)
	const local = "http://" + panelFixtureHost
	for _, target := range []string{panelCollectionPath, "/panel.css"} {
		for _, tc := range []struct {
			origins []string
			status  int
		}{
			{nil, 200},
			{[]string{local}, 200},
			{[]string{""}, 403},
			{[]string{"null"}, 403},
			{[]string{"http://external.invalid"}, 403},
			{[]string{"https://" + panelFixtureHost}, 403},
			{[]string{"http://127.0.0.1:51492"}, 403},
			{[]string{local, "http://external.invalid"}, 403},
		} {
			r := panelFixtureRequest(t, "GET", target, "")
			if target == "/panel.css" {
				r.Header.Del("X-Local-Panel")
			}
			for _, origin := range tc.origins {
				r.Header.Add("Origin", origin)
			}
			if tc.status == 403 {
				panelJSON(t, p, r, 403, "LOCAL_REQUEST_REQUIRED", nil)
			} else {
				panelRecord(t, p, r, 200)
			}
		}
	}
	r := panelFixtureRequest(t, "POST", panelEventPath, `{"op":"status"}`)
	r.Header.Add("Origin", "http://external.invalid")
	panelJSON(t, p, r, 403, "LOCAL_REQUEST_REQUIRED", nil)
}

func TestPanelHTTPRouteAndBodyLimits(t *testing.T) {
	p := emptyPanelFixture(t)
	for _, tc := range []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"OPTIONS", panelEventPath, "", 405, "METHOD"},
		{"DELETE", panelCollectionPath, "", 405, "METHOD"},
		{"GET", panelEventPath, "", 404, "NOT_FOUND"},
		{"GET", "/unknown", "", 404, "NOT_FOUND"},
		{"GET", "/api/unknown", "", 404, "NOT_FOUND"},
		{"GET", "/api/workspaces/ws01", "", 404, "NOT_FOUND"},
		{"GET", "/api/workspaces/../host", "", 400, "BAD_REQUEST"},
		{"POST", "/lab/event/", "{}", 404, "NOT_FOUND"},
		{"POST", panelCollectionPath, "", 400, "BAD_REQUEST"},
		{"POST", panelCollectionPath, `{"name":"工作"}{}`, 400, "BAD_REQUEST"},
		{"POST", panelCollectionPath, `{"name":"工作","extra":true}`, 400, "BAD_REQUEST"},
		{"POST", panelCollectionPath, `{"name":"通讯","role":"comm","target":"ws08"}`, 409, "PRECONDITION"},
	} {
		panelJSON(t, p, panelFixtureRequest(t, tc.method, tc.path, tc.body), tc.status, tc.code, nil)
	}
	if n := len(p.z.manager.List()); n != 0 {
		t.Fatal("unexpected allocation", n)
	}
	const status = `{"op":"status"}`
	atLimit := status + strings.Repeat(" ", (64<<10)-len(status))
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, atLimit), 200, "", nil)
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, atLimit+" "), 400, "BAD_REQUEST", nil)
}

func TestPanelHTTPEmptyCollectionAndCreate(t *testing.T) {
	p := emptyPanelFixture(t)
	type item struct {
		ID, Name, Role, State, Target string
		LinkedFrom, SetupMissing      []string
	}
	getList := func(n int) []item {
		t.Helper()
		var items []item
		panelJSON(t, p, panelFixtureRequest(t, "GET", panelCollectionPath, ""), 200, "", &items)
		if items == nil || len(items) != n {
			t.Fatalf("expected array of %d items, got %#v", n, items)
		}
		return items
	}
	getList(0)
	for _, tc := range []struct{ body, id, role, name string }{
		{`{"name":"工作区甲","cpus":1,"memoryMB":2048}`, "ws01", "work", "工作区甲"},
		{`{"role":"comm","name":"通讯区甲","target":"ws01"}`, "ws02", "comm", "通讯区甲"},
	} {
		var got item
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelCollectionPath, tc.body), 202, "", &got)
		if got.ID != tc.id || got.Name != tc.name || got.Role != tc.role || got.State != "running" || len(got.SetupMissing) != 0 {
			t.Fatalf("unexpected creation result: %+v", got)
		}
	}
	items := getList(2)
	if items[0].ID != "ws01" || items[1].ID != "ws02" || items[1].Target != items[0].ID || len(items[0].LinkedFrom) != 1 || items[0].LinkedFrom[0] != items[1].ID {
		t.Fatalf("unexpected collection: %+v", items)
	}
	var status struct {
		Action, Work, Comm string
		Linked             bool
	}
	panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, `{"op":"status"}`), 200, "", &status)
	if status.Action != "status" || status.Work != "ws01" || status.Comm != "ws02" || !status.Linked {
		t.Fatalf("wrong selection: %+v", status)
	}
}

func TestPanelHTTPBrowserEventAllowlist(t *testing.T) {
	p := emptyPanelFixture(t)
	send := func(body string, status int, code string) {
		t.Helper()
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, body), status, code, nil)
	}
	for _, body := range []string{
		`{"op":"bridge-pause","params":["off"]}`, `{"op":"mode-poll","mode":"pause-error"}`, `{"op":"mode-status","id":"ws02"}`,
		`{"op":"bridge-tick","tick":{}}`, `{"op":"bridge-status","tick":{"elapsed_ms":500}}`,
		`{"op":"bridge-status","id":"ws02"}`, `{"op":"bridge-status","mode":"manual"}`,
		`{"op":"bridge-status","message":{"text":"忽略"}}`, `{"op":"bridge-status","admin":{"argv":["allocate"]}}`,
		`{}`, `{"op":"admin"}`, `{"op":"panel-api"}`, `{"op":"observe"}`, `{"op":"checkpoint"}`, `{"op":"backend"}`,
		`{"op":"verify-delivery"}`, `{"op":"verify-delivery","id":"demo","delivery":[]}`,
		`{"op":"assistant","assistant":{}}`, `{"op":"assistant","id":"m","assistant":{"answer":"外部答复"}}`,
		`{"op":"assistant","id":"m","assistant":{"blocked":"prompt"}}`, `{"op":"assistant-status"}`,
		`{"op":"runtime-status","slot":1}`, `{"op":"jobs","slot":1}`, `{"op":"wait"}`, `{"op":"wait","id":"j","mode":"extra"}`,
		`{"op":"wait","id":"j","slot":1}`, `{"op":"cancel","id":"j"}`,
		`{"op":"compute","id":"m","task":"自检","mode":"detached"}`, `{"op":"compute","id":"m","task":"自检","mode":"background","slot":2}`,
		`{"op":"compute","task":"自检"}`, `{"op":"compute","id":"m","task":"自检","slot":1}`,
		`{"op":"compute","id":"m","task":"文档转PDF"}`, `{"op":"compute","id":"m","task":"自检","params":["extra"]}`,
		`{"op":"status","extra":true}`, `{"op":"message"}`, `{"op":"act","task":"文档转PDF"}`,
		`{"op":"act","task":"自检","params":["extra"]}`, `{"op":"act","task":"自检","answer":"test"}`,
	} {
		send(body, 400, "INVALID_EVENT")
	}
	// Valid shapes reach the empty session and fail its preconditions.
	send(`{"op":"assistant","id":"m","assistant":{}}`, 409, "PRECONDITION")
	send(`{"op":"assistant","id":"m","assistant":{"use_result":true}}`, 409, "PRECONDITION")
	send(`{"op":"compute","id":"m","task":"自检"}`, 409, "PRECONDITION")
	send(`{"op":"compute","id":"m","task":"自检","mode":"background"}`, 409, "PRECONDITION")
	send(`{"op":"wait","id":"j"}`, 409, "PRECONDITION")
	send(`{"op":"jobs"}`, 409, "PRECONDITION")
	send(`{"op":"runtime-status"}`, 409, "PRECONDITION")
	for _, task := range []string{"自检", "ZIP打包", "文件校验"} {
		send(`{"op":"act","task":"`+task+`"}`, 409, "PRECONDITION")
	}
	message := func(text string) string {
		return `{"op":"message","message":{"id":"m1","side":"L","title":"主控","text":"` + text + `"}}`
	}
	boundary := strings.Repeat("中", 1365) + "a"
	send(message(boundary), 409, "PRECONDITION")
	send(message(boundary+"b"), 400, "INVALID_EVENT")
	send(`{"op":"status"}`, 200, "")
}

func TestPanelHTTPBridgeStatus(t *testing.T) {
	const query = `{"op":"bridge-status"}`
	empty := emptyPanelFixture(t)
	var off struct{ Action, State string }
	panelJSON(t, empty, panelFixtureRequest(t, "POST", panelEventPath, query), 200, "", &off)
	if off.Action != "bridge-status" || off.State != "off" {
		t.Fatal(off)
	}
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(z.close)
	p := &localPanel{host: panelFixtureHost, z: z}
	pick := func(body string) row {
		t.Helper()
		var out row
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, body), 200, "", &out)
		return out
	}
	for _, origin := range []string{"", "http://external.invalid"} {
		r := panelFixtureRequest(t, "POST", panelEventPath, query)
		if origin == "" {
			r.Header.Del("Origin")
		} else {
			r.Header.Set("Origin", origin)
		}
		panelJSON(t, p, r, 403, "LOCAL_REQUEST_REQUIRED", nil)
	}
	panelJSON(t, p, panelFixtureRequest(t, "GET", "/api/bridge-status", ""), 404, "NOT_FOUND", nil)
	before := pick(`{"op":"status"}`)
	if v := pick(query); v["action"] != "bridge-status" || v["state"] != "starting" || v["contacts"] != float64(1) || v["groups"] != float64(1) || v["updated_at"] != float64(0) {
		t.Fatal(v)
	}
	z.loop.status = row{
		"action": "bridge-status", "state": "running", "manual": false, "contacts": 1, "groups": 1,
		"current": "codex", "queued": map[string]int{"codex": 2}, "sendq": 3, "updated_at": int64(1700000000),
		"notes": []string{"disk-low"},
	}
	want, _ := json.Marshal(z.loop.status)
	for range 2 {
		got, _ := json.Marshal(pick(query))
		if string(got) != string(want) {
			t.Fatalf("bridge snapshot changed: %s", got)
		}
	}
	after := pick(`{"op":"status"}`)
	if z.loop.serial != 0 || before["pending"] != after["pending"] || before["notices"] != after["notices"] || before["mode"] != after["mode"] {
		t.Fatalf("reading bridge status changed the session: %v -> %v", before, after)
	}
}

func TestPanelHTTPDemoEvents(t *testing.T) {
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(z.close)
	p := &localPanel{host: panelFixtureHost, z: z}
	for _, tc := range []struct{ body, action string }{
		{`{"op":"use-comm","id":"ws02"}`, "using"},
		{`{"op":"stations","id":"ws01","stations":[{"slot":1,"online":true},{"slot":2,"online":true}]}`, "stations"},
		{`{"op":"select","slot":2}`, "selected"},
		{`{"op":"advance","seconds":1}`, "flushed"},
		{`{"op":"message","message":{"id":"m1","title":"主控","side":"L","text":"请检查状态"}}`, "forward"},
		{`{"op":"dispatch-peek"}`, "notice"},
		{`{"op":"status"}`, "status"},
	} {
		var result struct {
			Action        string
			Slot, Pending int
		}
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, tc.body), 200, "", &result)
		if result.Action != tc.action || tc.action == "status" && (result.Slot != 2 || result.Pending != 1) {
			t.Fatalf("expected %s, got %+v", tc.action, result)
		}
	}
	// The early notice is separate from a final answer.
	for _, body := range []string{`{"op":"peek"}`, `{"op":"ack","id":"missing"}`} {
		panelJSON(t, p, panelFixtureRequest(t, "POST", panelEventPath, body), 409, "PRECONDITION", nil)
	}
}

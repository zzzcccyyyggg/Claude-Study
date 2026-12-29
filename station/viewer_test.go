package station

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type viewerCase struct {
	Viewer
	t   *testing.T
	ui  *VMUI
	m   Maintenance
	now time.Time
	key string
}

func newViewerCase(t *testing.T) *viewerCase {
	t.Helper()
	ui, now := testVMUI()
	return &viewerCase{t: t, ui: ui, now: now, m: Maintenance{Desktop: []VMAsset{fixtureAsset("desktop")}}}
}

func (v *viewerCase) control(path, body string) {
	v.t.Helper()
	fieldsOf(v.t, v.m.Handle(v.now, v.ui, "POST", "/api/vm/"+path, []byte(body)))
}

func (v *viewerCase) post(path, key, body string, code int) map[string]any {
	v.t.Helper()
	r := v.Handle(v.now, v.ui, &v.m, "POST", path, key, []byte(body))
	if r.Status != code {
		v.t.Fatalf("%s got %d want %d %s", path, r.Status, code, r.Body)
	}
	if code == 200 {
		return fieldsOf(v.t, r)
	}
	if code == 204 && len(r.Body) != 0 {
		v.t.Fatal("unexpected response body")
	}
	return nil
}

func (v *viewerCase) open() string {
	v.t.Helper()
	url := v.post("/api/vm/viewer", "", "{}", 200)["url"].(string)
	if !strings.HasPrefix(url, "about:blank#") {
		v.t.Fatal("expected inert URL")
	}
	initial := strings.TrimPrefix(url, "about:blank#")
	if initial == "" {
		v.t.Fatal("missing one-time link")
	}
	return initial
}
func (v *viewerCase) start() {
	v.t.Helper()
	v.control("prepare-desktop", "{}")
	v.control("config", `{"memory_mb":3072}`)
	v.control("start", "{}")
	v.key = v.post("/claim", v.open(), "{}", 200)["session"].(string)
}

func (v *viewerCase) ticket(request string) string {
	v.t.Helper()
	return v.post("/ticket", v.key, request, 200)["ticket"].(string)
}

const (
	testDesk = `{"kind":"desk","size":"100x30","geometry":"1600x900","dpi":"120"}`
	testDev  = `{"kind":"dev","size":"120x36"}`
	testRoot = `{"kind":"root","size":"160x48"}`
)

func TestViewerWindowAndOneTimeClaim(t *testing.T) {
	v := newViewerCase(t)
	if r := v.Handle(v.now, v.ui, &v.m, "GET", "/api/vm/viewer", "", nil); r.Status != 405 || r.Header["Allow"] != "POST" {
		t.Fatal(r)
	}
	v.post("/api/vm/viewer", "", "{}", 409)
	v.control("start", "{}")
	for _, body := range []string{"", "null", `{"url":"x"}`, "{}{}"} {
		v.post("/api/vm/viewer", "", body, 400)
	}
	v.Unsupported = true
	v.post("/api/vm/viewer", "", "{}", 409)
	v.Unsupported = false
	initial := v.open()
	v.post("/api/vm/viewer", "", "{}", 409)
	v.post("/claim", "", "{}", 403)
	v.post("/claim", "unknown", "{}", 403)
	v.post("/ping", initial, "{}", 403)
	v.post("/claim", initial, "null", 400)
	v.key = v.post("/claim", initial, "{}", 200)["session"].(string)
	if v.key == "" || v.key == initial {
		t.Fatal("initial handle survived exchange")
	}
	v.post("/claim", initial, "{}", 403)
	v.post("/ping", initial, "{}", 403)
	v.post("/close", "unknown", "", 403)
	v.post("/ping", v.key, "{}", 204)
	v.post("/close", v.key, "", 204)
	v.post("/ping", v.key, "{}", 403)
	if v.open() == initial {
		t.Fatal("link was reused")
	}
	v.now = v.now.Add(121 * time.Second)
	v.open()
}

func TestViewerGuestAndLayer(t *testing.T) {
	v := newViewerCase(t)
	v.control("start", "{}")
	v.key = v.post("/claim", v.open(), "{}", 200)["session"].(string)
	v.post("/ticket", v.key, testDesk, 409)
	v.ticket(testDev)
	v.RootUnavailable = true
	v.post("/ticket", v.key, testRoot, 409)
	v.RootUnavailable = false
	v.ticket(testRoot)
	v.control("config", `{"memory_mb":3072}`)
	v.post("/ticket", v.key, testDesk, 409)
	v.control("restart", `{"confirm":true}`)
	v.post("/ping", v.key, "{}", 403)
	v.key = v.post("/claim", v.open(), "{}", 200)["session"].(string)
	v.post("/ticket", v.key, testDesk, 409)
	v.control("prepare-desktop", "{}")
	v.post("/ticket", v.key, testDesk, 409)
	v.control("restart", `{"confirm":true}`)
	v.key = v.post("/claim", v.open(), "{}", 200)["session"].(string)
	v.ticket(testDesk)
}

func TestViewerDisplayAndFrame(t *testing.T) {
	v := newViewerCase(t)
	v.start()
	for _, body := range []string{`{"dpi":"120"}`, `{"geometry":"1920x1080","dpi":120}`, `{"geometry":"1920x1080","dpi":"150"}`, `{"dpi":"96","dpi":"120"}`} {
		v.post("/display", v.key, body, 400)
	}
	if d := v.post("/display", v.key, "{}", 200); d["geometry"] != "1600x900" || d["dpi"] != "120" {
		t.Fatal(d)
	}
	for _, body := range []string{`{"kind":"desk","geometry":"1920x1080"}`, `{"kind":"dev","size":"80x24"}`, `{"kind":"other"}`, `{"kind":"dev","size":"120x36","cmd":"x"}`} {
		v.post("/ticket", v.key, body, 400)
	}
	ticket := v.ticket(testDesk)
	connected := func() bool { return v.Sync(v.now, v.ui, &v.m) }
	frame := func(state string) bool { return v.Frame(v.now, v.ui, &v.m, ticket, state) }
	if connected() || frame("other") || !frame("connected") || frame("connected") || !connected() {
		t.Fatal("bad frame transition")
	}
	v.post("/display", v.key, `{"geometry":"2560x1440","dpi":"144"}`, 200)
	if s := v.ui.Power.View(v.ui.Activity); s.DesktopGeometry != "2560x1440" || s.DesktopDPI != "144" {
		t.Fatal(s)
	}
	next := `{"kind":"desk","geometry":"2560x1440","dpi":"144"}`
	v.post("/ticket", v.key, next, 409)
	v.now = v.now.Add(3 * time.Minute)
	if !connected() || !frame("closed") || connected() || frame("connected") {
		t.Fatal("stale desktop ticket")
	}
	v.ticket(next)
	v.control("config", `{"desktop_dpi":"96"}`)
	if s := v.post("/display", v.key, "{}", 200); s["dpi"] != "96" {
		t.Fatal(s)
	}
}

func TestViewerTicketLimitsIdleAndRevocation(t *testing.T) {
	v := newViewerCase(t)
	v.start()
	one := v.ticket(testDev)
	if !v.Frame(v.now, v.ui, &v.m, one, "connected") || v.Sync(v.now, v.ui, &v.m) {
		t.Fatal("terminal counted as desktop")
	}
	second := v.ticket(testRoot)
	for i := 2; i < 8; i++ {
		v.ticket(testDev)
	}
	v.post("/ticket", v.key, testDev, 409)
	v.now = v.now.Add(30 * time.Second)
	if v.Frame(v.now, v.ui, &v.m, second, "connected") || len(v.window.tabs) != 1 {
		t.Fatal("stale pending tickets")
	}
	if !v.Frame(v.now, v.ui, &v.m, one, "closed") {
		t.Fatal("connected terminal expired")
	}
	v.now = v.now.Add(2 * time.Minute)
	v.post("/ping", v.key, "{}", 204)
	v.now = v.now.Add(2*time.Minute + time.Second)
	v.post("/ping", v.key, "{}", 403)
	v.key = v.post("/claim", v.open(), "{}", 200)["session"].(string)
	desk := v.ticket(testDesk)
	if !v.Frame(v.now, v.ui, &v.m, desk, "connected") {
		t.Fatal("connect")
	}
	fieldsOf(t, v.ui.ConfirmConnection(v.now, v.ui.ConnectionEpoch(), []string{}))
	if v.Sync(v.now, v.ui, &v.m) || v.window != nil {
		t.Fatal("window retained after revocation")
	}
	v.post("/ping", v.key, "{}", 403)
	v.post("/api/vm/viewer", "", "{}", 409)
}

func TestViewerTextIsOnlyACount(t *testing.T) {
	v := newViewerCase(t)
	v.start()
	count := func(ticket, text string, code int) map[string]any {
		body, _ := json.Marshal(map[string]string{"ticket": ticket, "text": text})
		return v.post("/text", v.key, string(body), code)
	}
	id := v.ticket(testDesk)
	count(id, "abc", 409)
	if !v.Frame(v.now, v.ui, &v.m, id, "connected") {
		t.Fatal("connect")
	}
	count(id, "", 400)
	r := count(id, "A\x00中\t\r\n", 200)
	if len(r) != 3 || r["sent"] != float64(5) || r["skipped"] != float64(1) || r["truncated"] != false {
		t.Fatal(r)
	}
	r = count(id, strings.Repeat("测", 2001), 200)
	if r["sent"] != float64(2000) || r["truncated"] != true {
		t.Fatal(r)
	}
	v.post("/close", v.key, "", 204)
	count(id, "abc", 403)
}

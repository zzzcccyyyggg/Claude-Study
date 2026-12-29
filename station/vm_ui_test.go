package station

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func testVMUI() (*VMUI, time.Time) {
	now := time.Unix(500, 0)
	profile, status := testProfile()
	return &VMUI{Power: NewPower(profile, status, now), Status: Status{Online: true, Paired: true, Effective: []string{"native"}}}, now
}
func fieldsOf(t *testing.T, r VMUIReply) map[string]any {
	t.Helper()
	var v map[string]any
	if r.Status != 200 || r.Header["Content-Type"] != "application/json" || json.Unmarshal(r.Body, &v) != nil {
		t.Fatalf("%+v %s", r, r.Body)
	}
	return v
}
func TestVMUIStateConfigRestart(t *testing.T) {
	ui, now := testVMUI()
	call := func(method, path, data string) map[string]any {
		return fieldsOf(t, ui.Handle(now, method, path, []byte(data)))
	}
	state := call("GET", "/api/state", "")
	if state["vm_state"] != "off" || state["log"] == nil || state["supported"] == nil || state["folder"] == nil || state["settings"] == nil {
		t.Fatal(state)
	}
	cfg := call("GET", "/api/vm/config", "")
	if cfg["state"] != "off" || cfg["max_memory_mb"] != float64(3584) || cfg["vm_state"] != nil {
		t.Fatal(cfg)
	}
	state = call("POST", "/api/vm/start", "{}")
	if state["vm_state"] != "running" || state["vm_memory_mb"] != float64(2048) || state["status"] == nil {
		t.Fatal(state)
	}
	cfg = call("POST", "/api/vm/config", `{"memory_mb":3072,"disk_gb":45,"idle_minutes":0,"desktop_dpi":"144","desktop_geometry":"1920x1080"}`)
	if cfg["running_memory_mb"] != float64(2048) || cfg["memory_mb"] != float64(3072) || cfg["idle_minutes"] != float64(0) || cfg["disk_gb"] != float64(45) || cfg["desktop_dpi"] != "144" || cfg["desktop_geometry"] != "1920x1080" {
		t.Fatal(cfg)
	}
	ui.DesktopBusy = true
	body := []byte(`{"confirm":true}`)
	r := ui.Handle(now, "POST", "/api/vm/restart", body)
	if r.Status != 409 || r.Header["X-VM-Confirm"] != "" || !ui.Power.View(ui.Activity).MemoryPending() {
		t.Fatal(r)
	}
	ui.DesktopBusy = false
	cfg = call("POST", "/api/vm/restart", string(body))
	if cfg["state"] != "running" || cfg["running_memory_mb"] != float64(3072) || cfg["vm_state"] != nil {
		t.Fatal(cfg)
	}
}
func TestVMUIConflictAndConfirmedShutdown(t *testing.T) {
	ui, now := testVMUI()
	fieldsOf(t, ui.Handle(now, "POST", "/api/vm/start", []byte("{}")))
	ui.Activity = GuestActivity{Copies: 1}
	r := ui.Handle(now, "POST", "/api/vm/stop", []byte("{}"))
	if r.Status != 409 || r.Header["X-VM-Confirm"] != "required" || !strings.Contains(string(r.Body), "文件传输") || ui.Power.State() != "running" || ui.Activity.Copies != 1 {
		t.Fatal(r)
	}
	state := fieldsOf(t, ui.Handle(now, "POST", "/api/vm/stop", []byte(`{"confirm":true}`)))
	if state["vm_state"] != "off" || ui.Activity.busy() || ui.Power.ReservedMB() != 0 {
		t.Fatal(state)
	}
}
func TestVMUIRejectInvalidRequestsAtomically(t *testing.T) {
	ui, now := testVMUI()
	before := ui.Power.View(ui.Activity)
	for _, q := range []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/api/vm/start", "", 405}, {"POST", "/api/state", "{}", 405}, {"POST", "/api/vm", "{}", 404},
		{"POST", "/api/vm/start", `{"confirm":true}`, 400}, {"POST", "/api/vm/stop", `{"confirm":"true"}`, 400},
		{"POST", "/api/vm/config", `{"memory_mb":3072,"disk_gb":59}`, 400},
		{"POST", "/api/vm/config", `{"memory_mb":3072,"idle_minutes":null}`, 400},
		{"POST", "/api/vm/config", `{"memory_mb":3072,"memory_mb":2048}`, 400},
		{"POST", "/api/vm/config", `{"memory_mb":2048.1}`, 400},
		{"POST", "/api/vm/config", `{"memory_mb":3072,"state":"running"}`, 400},
		{"POST", "/api/vm/config", `{"memory_mb":3072}{}`, 400},
		{"POST", "/api/vm/config", "null", 400}, {"POST", "/api/vm/config", "[]", 400},
	} {
		r := ui.Handle(now, q.method, q.path, []byte(q.body))
		if r.Status != q.want || r.Header["X-VM-Confirm"] != "" || ui.Power.View(ui.Activity) != before {
			t.Fatal(q, r)
		}
	}
}
func TestVMUICancelInFlightStart(t *testing.T) {
	ui, now := testVMUI()
	ui.Status.Paused = true
	if reply := ui.Handle(now, "POST", "/api/vm/start", []byte("{}")); reply.Status != 409 || string(reply.Body) != "暂停干活时不能开机。" {
		t.Fatal(reply)
	}
	ui.Status.Paused = false
	seq, e := ui.Power.BeginManual(now, "start", false, ownerAccess, ui.Activity)
	if e != nil {
		t.Fatal(e)
	}
	v := fieldsOf(t, ui.Handle(now, "GET", "/api/state", nil))
	if v["vm_state"] != "starting" {
		t.Fatal(v)
	}
	stopped := fieldsOf(t, ui.Handle(now, "POST", "/api/vm/stop", []byte("{}")))
	if _, e := ui.Power.AdvanceManual(now, seq, nil); e == nil || stopped["vm_state"] != "off" || ui.Power.State() != "off" {
		t.Fatal(stopped, e)
	}
}

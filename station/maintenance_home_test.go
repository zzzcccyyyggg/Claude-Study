package station

import (
	"bytes"
	"testing"
)

func TestMaintenanceHomeDesktopSequence(t *testing.T) {
	ui, now := testVMUI()
	m := Maintenance{Disk: VMWorkDisk{ID: "test"}, Desktop: []VMAsset{fixtureAsset("desktop")}}
	home := func(method, path, body, want string) {
		t.Helper()
		token, owner, id, size := m.token, m.owner, m.displayedID, m.displayedSize
		r := m.HandleContext(t.Context(), now, ui, method, path, []byte(body))
		state := fieldsOf(t, r)
		if state["vm_desktop"] != want || state["vm_state"] != ui.Power.State() || state["settings"] == nil || state["status"] == nil {
			t.Fatalf("%s: got desktop %v in state %v, want %s", path, state["vm_desktop"], state["vm_state"], want)
		}
		if token != m.token || owner != m.owner || id != m.displayedID || size != m.displayedSize {
			t.Fatal("home response created or changed a disk confirmation", path)
		}
		for _, key := range []string{"disk_token", "desktop_state", "vm_desktop_size", "vm_desktop_download_percent", "vm_channel"} {
			if _, exists := state[key]; exists {
				t.Fatal("unexpected configuration or unavailable observation", path, key)
			}
		}
		if token != "" && bytes.Contains(r.Body, []byte(token)) {
			t.Fatal("home leaked a disk confirmation")
		}
	}
	config := func(path, body, want string) {
		t.Helper()
		r := m.Handle(now, ui, "POST", path, []byte(body))
		data := fieldsOf(t, r)
		if data["desktop_state"] != want || data["vm_desktop"] != nil {
			t.Fatal("configuration and home fields were mixed", path)
		}
	}
	home("GET", "/api/state", "", "missing")
	home("POST", "/api/vm/start", "{}", "missing")
	config("/api/vm/prepare-desktop", "{}", "ready")
	home("GET", "/api/state", "", "ready")
	config("/api/vm/config", `{"memory_mb":3072}`, "ready")
	config("/api/vm/restart", `{"confirm":true}`, "attached")
	home("GET", "/api/state", "", "attached")
	const settings = `{"tiers":["native"],"paused":false,"update_disabled":false,"max_jobs":4,"cpu_percent":50,"memory_mb":4096,"folder_gb":100}`
	home("POST", "/api/settings", settings, "attached")
	home("POST", "/api/vm/stop", "{}", "ready")
	home("POST", "/api/vm/start", "{}", "attached")
	home("POST", "/api/connection", `{"disconnected":true}`, "ready")
	home("GET", "/api/state", "", "ready")
	home("POST", "/api/connection", `{"disconnected":false}`, "ready")
	home("GET", "/api/state", "", "ready")
}

func TestMaintenanceHomeDesktopBusyAndFailure(t *testing.T) {
	ui, now := testVMUI()
	m := Maintenance{Disk: VMWorkDisk{ID: "test"}}
	ui.DesktopBusy = true
	if state := fieldsOf(t, m.Handle(now, ui, "GET", "/api/state", nil)); state["vm_desktop"] != "preparing" || m.token != "" {
		t.Fatal("missing busy state or unexpected disk confirmation")
	}
	config := fieldsOf(t, m.Handle(now, ui, "GET", "/api/vm/config", nil))
	if config["desktop_state"] != "preparing" || config["can_clear"] != false || m.token == "" {
		t.Fatal("busy configuration is inconsistent")
	}
	old := m.token
	m.Disk.ID = "replacement"
	ui.DesktopBusy = false
	if r := m.Handle(now, ui, "POST", "/api/vm/prepare-desktop", []byte("{}")); r.Status != 409 {
		t.Fatal("missing desktop asset was accepted")
	}
	if state := fieldsOf(t, m.Handle(now, ui, "GET", "/api/state", nil)); state["vm_desktop"] != "missing" || old != m.token {
		t.Fatal("failed preparation changed state or renewed an old confirmation")
	}
	if r := m.Handle(now, ui, "POST", "/api/vm/clear", maintenanceBody(old)); r.Status != 409 {
		t.Fatal("home read authorized a replacement disk")
	}
	if r := m.Handle(now, ui, "POST", "/api/state", []byte("{}")); r.Status != 405 || r.Header["Allow"] != "GET" {
		t.Fatal("method failure was decorated as a state response")
	}
}

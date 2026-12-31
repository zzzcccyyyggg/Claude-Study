package station

import (
	"context"
	"crypto/sha256"
	"fmt"
	"reflect"
	"testing"
)

func fixtureAsset(s string) VMAsset {
	b := []byte(s)
	return VMAsset{Name: "sample", Size: int64(len(b)), SHA256: fmt.Sprintf("%x", sha256.Sum256(b)), Data: b}
}
func maintenanceBody(token string) []byte {
	return []byte(fmt.Sprintf("{\"confirm\":true,\"disk_token\":%q}", token))
}

func TestMaintenanceVerifyAndStage(t *testing.T) {
	ui, now := testVMUI()
	f := fixtureAsset("offline fixture")
	m := Maintenance{Installed: []VMAsset{f}, Channel: []VMAsset{f}}
	verify := func(body string) VMUIReply { return m.Handle(now, ui, "POST", "/api/vm/verify", []byte(body)) }
	if v := fieldsOf(t, verify("{}")); v["ok"] != true || v["repair_ready"] != nil {
		t.Fatal(v)
	}
	for _, s := range []string{"null", "{\"local_only\":null}", "{\"local_only\":0}", "{\"local_only\":true,\"local_only\":false}", "{\"dir\":\"x\"}"} {
		if verify(s).Status != 400 {
			t.Fatal(s)
		}
	}
	m.Installed[0].Data = []byte("offline FixturE")
	if verify("{\"local_only\":true}").Status != 409 || len(m.Repair) != 0 {
		t.Fatal("unexpected channel use")
	}
	ui.Status.Online = false
	if verify("{}").Status != 409 {
		t.Fatal("no channel")
	}
	ui.Status.Online = true
	if v := fieldsOf(t, verify("{}")); v["repair_ready"] != true || v["ok"] != false {
		t.Fatal(v)
	}
	ui.Status.Online = false
	if v := fieldsOf(t, verify("{\"local_only\":true}")); v["repair_ready"] != true || checkedAssets(m.Installed, m.Installed) {
		t.Fatal("repair was installed")
	}
	m.Repair = []VMAsset{fixtureAsset("tampered bytes!")}
	if verify("{\"local_only\":true}").Status != 409 {
		t.Fatal("wrong digest accepted")
	}
	if checkedAssets([]VMAsset{f, f}, []VMAsset{f, f}) {
		t.Fatal("duplicate release member")
	}
	m.Verifying = true
	if verify("{}").Status != 409 {
		t.Fatal("overlapping check")
	}
}

func TestMaintenanceDiskTokenAndRetention(t *testing.T) {
	ui, now := testVMUI()
	disk := VMWorkDisk{ID: "sample", Projects: []string{"p"}, Tools: []string{"t"}, Packages: []string{"a"}, DesktopData: []string{"d"}, Cache: []string{"c"}, SystemChanges: []string{"edited"}}
	m := Maintenance{Disk: disk}
	call := func(action string, body []byte) VMUIReply { return m.Handle(now, ui, "POST", "/api/vm/"+action, body) }
	cfg := fieldsOf(t, m.Handle(now, ui, "GET", "/api/vm/config", nil))
	token := cfg["disk_token"].(string)
	if token == "" || token != m.View(ui).DiskToken || cfg["can_clear"] != true {
		t.Fatal(cfg)
	}
	body := maintenanceBody(token)
	if call("clear", []byte("{}")).Status != 400 || call("reset-system", maintenanceBody("other")).Status != 409 {
		t.Fatal("confirmation")
	}
	m.Disk.ID = "changed"
	if call("clear", body).Status != 409 {
		t.Fatal("new disk accepted stale confirmation")
	}
	m.Disk.ID = disk.ID
	ui.Activity.Copies = 1
	if call("clear", body).Status != 409 {
		t.Fatal("active transfer ignored")
	}
	ui.Activity.Copies = 0
	ui.Status.Online = false
	if call("reset-system", body).Status != 409 || !reflect.DeepEqual(m.Disk, disk) || ui.Power.State() != "off" {
		t.Fatal("failed reset changed state")
	}
	ui.Status.Online = true
	v := fieldsOf(t, call("reset-system", body))
	disk.SystemChanges = nil
	if !reflect.DeepEqual(m.Disk, disk) || v["state"] != "running" || v["can_clear"] != false {
		t.Fatal(v, m.Disk)
	}
	if call("clear", maintenanceBody(m.View(ui).DiskToken)).Status != 409 {
		t.Fatal("running guest accepted")
	}
	fieldsOf(t, call("stop", []byte("{}")))
	if call("clear", body).Status != 409 {
		t.Fatal("old token re-used")
	}
	fresh := maintenanceBody(m.View(ui).DiskToken)
	cleared := fieldsOf(t, call("clear", fresh))
	if cleared["has_disk"] != false || cleared["used_bytes"] != float64(0) || cleared["disk_token"] != nil || !reflect.DeepEqual(m.Disk, VMWorkDisk{}) {
		t.Fatal(cleared)
	}
	if call("clear", fresh).Status != 409 {
		t.Fatal("duplicate clear")
	}
}

func TestMaintenanceDesktopActivation(t *testing.T) {
	ui, now := testVMUI()
	m := Maintenance{}
	path := "/api/vm/prepare-desktop"
	if r := m.Handle(now, ui, "GET", path, nil); r.Status != 405 || r.Header["Allow"] != "POST" {
		t.Fatal(r)
	}
	prepare := func() VMUIReply { return m.Handle(now, ui, "POST", path, []byte("{}")) }
	if prepare().Status != 409 || m.View(ui).DesktopState != "missing" {
		t.Fatal("missing desktop mounted")
	}
	fieldsOf(t, m.Handle(now, ui, "POST", "/api/vm/start", []byte("{}")))
	m.Desktop = []VMAsset{fixtureAsset("desktop")}
	ui.DesktopBusy = true
	if prepare().Status != 409 {
		t.Fatal("duplicate work")
	}
	ui.DesktopBusy = false
	if cfg := fieldsOf(t, prepare()); cfg["desktop_state"] != "ready" {
		t.Fatal(cfg)
	}
	cfg := fieldsOf(t, m.Handle(now, ui, "POST", "/api/vm/restart", []byte("{\"confirm\":true}")))
	if cfg["desktop_state"] != "attached" {
		t.Fatal(cfg)
	}
}

func TestMaintenanceResetContextRoutesVMLifecycle(t *testing.T) {
	ui, now := testVMUI()
	r := &recordingVMLifecycle{}
	if err := ui.Power.SetVMLifecycle(r, VMTarget{Name: "workspace-vm"}); err != nil {
		t.Fatal(err)
	}
	m := Maintenance{Disk: VMWorkDisk{ID: "sample", SystemChanges: []string{"edited"}}}
	token := m.View(ui).DiskToken
	reply := m.HandleContext(context.Background(), now, ui, "POST", "/api/vm/reset-system", maintenanceBody(token))
	if reply.Status != 200 {
		t.Fatalf("status=%d body=%s", reply.Status, reply.Body)
	}
	if r.ensures != 1 || r.stops != 0 || ui.Power.State() != "running" || len(m.Disk.SystemChanges) != 0 {
		t.Fatalf("ensures=%d stops=%d state=%s changes=%v", r.ensures, r.stops, ui.Power.State(), m.Disk.SystemChanges)
	}
}

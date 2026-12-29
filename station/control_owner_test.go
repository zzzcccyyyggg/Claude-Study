package station

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func saveOwner(t *testing.T, ui *VMUI, now time.Time, tiers []string, paused bool, mb int, extra map[string]any) VMUIReply {
	t.Helper()
	m := map[string]any{"tiers": tiers, "paused": paused, "max_jobs": 4, "cpu_percent": 50, "memory_mb": mb, "folder_gb": 100, "update_disabled": false}
	for k, v := range extra {
		m[k] = v
	}
	raw, e := json.Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	return ui.Handle(now, "POST", "/api/settings", raw)
}
func TestOwnerTierPauseAndMemoryRevocation(t *testing.T) {
	ui, now := testVMUI()
	ui.Status.Allowed = []string{"task", "native"}
	tiers := []string{"task", "script", "native"}
	fieldsOf(t, saveOwner(t, ui, now, tiers, false, 4096, map[string]any{"vm_web_sharing": true, "allow_task_sleep": true}))
	fieldsOf(t, ui.Handle(now, "POST", "/api/vm/start", []byte("{}")))
	ui.Activity.Jobs = 1
	ui.Work = []ControlActivity{{Kind: "task"}, {Kind: "native"}}
	fieldsOf(t, saveOwner(t, ui, now, []string{"task", "script"}, false, 4096, nil))
	if !slices.Equal(ui.Status.Effective, []string{"task"}) || len(ui.Work) != 1 || ui.Work[0].Kind != "task" || ui.Power.State() != "off" || ui.Activity.busy() {
		t.Fatal(ui)
	}
	fieldsOf(t, saveOwner(t, ui, now, tiers, true, 4096, nil))
	if !ui.Status.Online || len(ui.Status.Effective) != 0 || len(ui.Work) != 0 || !ui.Power.limits.AllowTaskSleep || !ui.Power.limits.VMWebSharing {
		t.Fatal(ui)
	}
	fieldsOf(t, saveOwner(t, ui, now, tiers, false, 4096, nil))
	if !slices.Equal(ui.Status.Effective, []string{"task", "native"}) || ui.Power.State() != "off" {
		t.Fatal(ui)
	}
	fieldsOf(t, ui.Handle(now, "POST", "/api/vm/start", []byte("{}")))
	fieldsOf(t, saveOwner(t, ui, now, tiers, false, 2560, nil))
	if ui.Power.State() != "running" {
		t.Fatal("exact fit")
	}
	fieldsOf(t, saveOwner(t, ui, now, tiers, false, 2048, nil))
	if ui.Power.State() != "off" || ui.Power.ReservedMB() != 0 {
		t.Fatal("guest and reserve no longer fit")
	}
}
func TestOwnerConnectionReauthorization(t *testing.T) {
	ui, now := testVMUI()
	seq, e := ui.Power.BeginManual(now, "start", false, ownerAccess, ui.Activity)
	if e != nil {
		t.Fatal(e)
	}
	old := ui.ConnectionEpoch()
	fieldsOf(t, ui.Handle(now, "POST", "/api/connection", []byte(`{"disconnected":true}`)))
	if _, e = ui.Power.AdvanceManual(now, seq, nil); e == nil || ui.Power.State() != "off" || ui.Status.Online || !ui.Status.Paired {
		t.Fatal(ui)
	}
	fieldsOf(t, ui.Handle(now, "POST", "/api/connection", []byte(`{"disconnected":false}`)))
	if ui.Status.Online || len(ui.Status.Effective) != 0 || ui.Power.limits.Disconnected {
		t.Fatal("reconnect granted access before server confirmation")
	}
	if r := ui.ConfirmConnection(now, old, []string{"native"}); r.Status != 409 || ui.Status.Online {
		t.Fatal(r)
	}
	fieldsOf(t, ui.ConfirmConnection(now, ui.ConnectionEpoch(), []string{"task"}))
	if !ui.Status.Online || len(ui.Status.Effective) != 0 {
		t.Fatal(ui.Status)
	}
	fieldsOf(t, ui.ConfirmConnection(now, ui.ConnectionEpoch(), []string{"native"}))
	if !slices.Equal(ui.Status.Effective, []string{"native"}) {
		t.Fatal(ui.Status)
	}
}
func TestOwnerSettingsValidationIsAtomic(t *testing.T) {
	ui, now := testVMUI()
	fieldsOf(t, ui.Handle(now, "POST", "/api/vm/start", []byte("{}")))
	before := string(ui.state().Body)
	for _, r := range []VMUIReply{
		ui.Handle(now, "POST", "/api/settings", []byte(`{"paused":true}`)),
		ui.Handle(now, "POST", "/api/connection", []byte(`{"disconnected":true,"paused":true}`)),
		saveOwner(t, ui, now, []string{"task", "task"}, true, 4096, nil),
		saveOwner(t, ui, now, []string{"bogus"}, true, 4096, nil),
		saveOwner(t, ui, now, []string{}, true, 512, map[string]any{"cpu_percent": 101}),
		saveOwner(t, ui, now, []string{}, true, 512, map[string]any{"disconnected": true}),
	} {
		if r.Status != 400 || string(ui.state().Body) != before {
			t.Fatal("partial commit", r)
		}
	}
}

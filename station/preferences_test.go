package station

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPreferenceDefaultsAndLoad(t *testing.T) {
	host := HostFacts{CPUCount: 8, MemoryMB: 8192}
	want := Settings{Tiers: []string{"task", "script"}, MaxJobs: 4, CPUPercent: 50, MemoryMB: 4096, FolderGB: 100}
	if s, e := ParsePreferences(nil, host, nil); e != nil || !reflect.DeepEqual(s, want) {
		t.Fatal(s, e)
	}
	if got := DefaultPreferences(host, []string{}); got.Tiers == nil || len(got.Tiers) != 0 {
		t.Fatal(got)
	}
	if got := DefaultPreferences(host, []string{"native", "script"}); !slices.Equal(got.Tiers, []string{"script"}) {
		t.Fatal(got)
	}
	for _, v := range []string{"", "null", "{}", `{"paused":true}`, `{"tiers":null}`, `{"Tiers":[]}`,
		`{"tiers":["task","task"]}`, `{"tiers":["unknown"]}`, `{"tiers":["task"],"tiers":[]}`,
		`{"tiers":[],"unrelated":true}`, `{"tiers":[]} []`, `{"tiers":[],"paused":"true"}`, strings.Repeat(" ", 4096) + `{"tiers":[]}`} {
		if got, e := ParsePreferences([]byte(v), host, nil); e == nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("fallback for %q: %#v %v", v, got, e)
		}
	}
	s, e := ParsePreferences([]byte(`{"tiers":[],"paused":true,"cpu_percent":110,"memory_mb":99999,"max_jobs":40,"folder_gb":-1}`), host, nil)
	if e != nil || !s.Paused || s.Tiers == nil || len(s.Tiers) != 0 || s.MaxJobs != 8 || s.CPUPercent != 100 || s.MemoryMB != 6144 || s.FolderGB != 1 {
		t.Fatal(s, e)
	}
	s, e = ParsePreferences([]byte(`{"tiers":["native","task"],"disconnected":true,"allow_task_sleep":true}`), host, []string{"task"})
	if e != nil || !s.Disconnected || !s.AllowTaskSleep || !slices.Equal(s.Tiers, []string{"task"}) {
		t.Fatal(s, e)
	}
}

func TestPreferenceReplacementBytes(t *testing.T) {
	host := HostFacts{CPUCount: 8, MemoryMB: 8192}
	raw, e := (Settings{}).PreferenceJSON()
	if e != nil || string(raw) != "{\n \"tiers\": [],\n \"paused\": false\n}\n" {
		t.Fatal(string(raw), e)
	}
	s := DefaultPreferences(host, nil)
	s.Paused, s.Disconnected, s.VMWebSharing, s.AllowTaskSleep, s.UpdateDisabled = true, true, true, true, true
	s.Tiers = []string{"native", "script", "task"}
	body, e := s.PreferenceJSON()
	if e != nil || !json.Valid(body) || !bytes.HasSuffix(body, []byte("}\n")) {
		t.Fatal(e)
	}
	got, e := ParsePreferences(body, host, nil)
	if e != nil || !reflect.DeepEqual(got, s) {
		t.Fatal(got, e)
	}
	got.Tiers[0] = "task"
	body[0] = 0
	out, e := s.PreferenceJSON()
	if e != nil || !json.Valid(out) || s.Tiers[0] != "native" {
		t.Fatal("shared snapshot")
	}
	for _, bad := range []Settings{{Tiers: []string{"task", "task"}}, {Tiers: []string{"other"}}, {MaxJobs: 17}, {CPUPercent: 9}, {FolderGB: 100001}, {MemoryMB: 128}} {
		if b, e := bad.PreferenceJSON(); e == nil || b != nil {
			t.Fatal("invalid replacement", bad)
		}
	}
}

func TestPreferenceSaveNoPartialWrites(t *testing.T) {
	host := HostFacts{CPUCount: 8, MemoryMB: 8192}
	prev := DefaultPreferences(host, nil)
	prev.AllowTaskSleep, prev.VMWebSharing, prev.Disconnected = true, true, true
	body := `{"tiers":["native"],"paused":true,"update_disabled":true,"max_jobs":2,"cpu_percent":80,"memory_mb":3072,"folder_gb":25}`
	saved, _ := prev.PreferenceJSON()
	for _, caseBody := range []string{
		strings.Replace(body, `"max_jobs":2`, `"max_jobs":9`, 1),
		strings.Replace(body, `"cpu_percent":80`, `"cpu_percent":0`, 1),
		strings.Replace(body, `"memory_mb":3072`, `"memory_mb":8192`, 1),
		strings.Replace(body, `"folder_gb":25`, `"folder_gb":0`, 1),
		strings.Replace(body, `"paused":true,`, "", 1),
		strings.Replace(body, `"paused":true`, `"paused":null`, 1),
		strings.Replace(body, `"paused":true`, `"paused":true,"paused":false`, 1),
		strings.Replace(body, `"paused":true`, `"paused":true,"disconnected":false`, 1),
	} {
		got, e := prev.SavePreferences([]byte(caseBody), host, nil)
		after, _ := got.PreferenceJSON()
		still, _ := prev.PreferenceJSON()
		if e == nil || !bytes.Equal(saved, after) || !bytes.Equal(saved, still) {
			t.Fatal("failed transaction changed owner preferences", caseBody)
		}
	}
	if _, e := prev.SavePreferences([]byte(body), host, []string{"task"}); e == nil {
		t.Fatal("unsupported tier")
	}
	next, e := prev.SavePreferences([]byte(body), host, nil)
	if e != nil || !next.Paused || !next.UpdateDisabled || !next.AllowTaskSleep || !next.VMWebSharing || !next.Disconnected || !slices.Equal(next.Tiers, []string{"native"}) {
		t.Fatal(next, e)
	}
	next.Tiers[0] = "script"
	if prev.Tiers[0] != "task" {
		t.Fatal("shared tier backing")
	}
}

func TestPreferenceServerGrantsAndConnection(t *testing.T) {
	cfg := DefaultPreferences(HostFacts{}, nil)
	old := Status{Paired: true, Online: true, Allowed: []string{"native", "script", "script", "task", "invalid"}, Problem: "prior"}
	st := cfg.PreferenceStatus(old, nil)
	if !st.Online || !slices.Equal(st.Mine, []string{"task", "script"}) || !slices.Equal(st.Effective, []string{"script", "task"}) {
		t.Fatal(st)
	}
	st.Effective[0] = "task"
	st.Mine[0] = "script"
	st.Allowed[0] = "task"
	if cfg.Tiers[0] != "task" || old.Allowed[0] != "native" {
		t.Fatal("status aliases input")
	}
	cfg.Paused = true
	st = cfg.PreferenceStatus(old, nil)
	if !st.Online || !st.Paused || st.Effective == nil || len(st.Effective) != 0 {
		t.Fatal(st)
	}
	st.Allowed = []string{"native", "task"}
	cfg.Paused = false
	st = cfg.PreferenceStatus(st, nil)
	if st.Paused || !slices.Equal(st.Effective, []string{"task"}) {
		t.Fatal(st)
	}
	st.Allowed = nil
	if len(cfg.PreferenceStatus(st, nil).Effective) != 0 {
		t.Fatal("stale effective permissions")
	}
	now := time.Unix(100, 0).UTC()
	off, st, e := cfg.SetConnection(true, old, now)
	if e != nil || !off.Disconnected || st.Online || !st.Paired || st.Problem != "" || st.Since != now || len(st.Allowed) != 0 || len(st.Effective) != 0 {
		t.Fatal(st, e)
	}
	_, same, e := off.SetConnection(true, st, now.Add(time.Second))
	if e != nil || !reflect.DeepEqual(st, same) {
		t.Fatal("duplicate disconnect", same)
	}
	on, st, e := off.SetConnection(false, st, now.Add(2*time.Second))
	if e != nil || on.Disconnected || st.Online || len(st.Effective) != 0 || len(st.Allowed) != 0 || st.Since != now.Add(2*time.Second) {
		t.Fatal(st, e)
	}
	if got, _, e := cfg.SetConnection(true, Status{}, now); e == nil || !reflect.DeepEqual(got, cfg) {
		t.Fatal(got, e)
	}
}

func TestPreferenceOwnerPauseAndResume(t *testing.T) {
	ui, now := testVMUI()
	ui.Status.Allowed = []string{"task", "native", "script"}
	tiers := []string{"task", "script", "native"}
	fieldsOf(t, saveOwner(t, ui, now, tiers, false, 4096, nil))
	fieldsOf(t, ui.Handle(now, "POST", "/api/vm/start", []byte("{}")))
	ui.Work = []ControlActivity{{Kind: "task", State: "queued"}, {Kind: "script", State: "running"}, {Kind: "native", State: "running"}, {Kind: "transfer", Done: 1, Total: 2}}
	ui.Activity = GuestActivity{Jobs: 1, Copies: 1, Ports: 1}
	fieldsOf(t, saveOwner(t, ui, now, tiers, true, 4096, nil))
	state, cfg, supported := ui.status()
	if !state.Online || !cfg.Paused || len(state.Effective) != 0 || len(ui.Work) != 0 || ui.Activity.busy() || ui.Power.State() != "off" {
		t.Fatal("incomplete pause")
	}
	data, e := cfg.PreferenceJSON()
	reloaded, err := ParsePreferences(data, ui.Power.profile.Host, supported)
	if e != nil || err != nil || !reflect.DeepEqual(cfg, reloaded) {
		t.Fatal(e, err, reloaded)
	}
	fieldsOf(t, ui.ConfirmConnection(now, ui.ConnectionEpoch(), []string{"script"}))
	if len(ui.Status.Effective) != 0 {
		t.Fatal("grants bypassed pause")
	}
	fieldsOf(t, saveOwner(t, ui, now, tiers, false, 4096, nil))
	if !slices.Equal(ui.Status.Effective, []string{"script"}) || ui.Power.State() != "off" || len(ui.Work) != 0 || ui.Activity.busy() {
		t.Fatal("stale grants or jobs resumed")
	}
}

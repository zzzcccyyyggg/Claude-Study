package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wscompute/workspace"
)

const ownerChoice = `{"tiers":["task"],"paused":false,"update_disabled":false,"max_jobs":2,"cpu_percent":30,"memory_mb":1536,"folder_gb":9}`
const desktopOne = "/ws01/stations/1/"

func TestDesktopStationReplay(t *testing.T) {
	f := collectionStart(t, false)
	current := func() workspace.DesktopStation {
		return f.panel("GET", desktopOne+"state", "", 200)["data"].(workspace.DesktopStation)
	}
	if current().Configured {
		t.Fatal("new slot already has owner settings")
	}
	for _, body := range []string{
		`{"tiers":["task"]}`,
		strings.Replace(ownerChoice, `"task"`, `"native"`, 1),
		strings.Replace(ownerChoice, `"paused":false`, `"paused":true,"paused":false`, 1),
		strings.Replace(ownerChoice, `"memory_mb":1536`, `"memory_mb":65536`, 1)} {
		f.panel("POST", desktopOne+"settings", body, 400)
	}
	f.panel("GET", "/ws02/stations/1/state", "", 409)
	f.panel("GET", "/ws01/stations/3/state", "", 409)
	f.panel("POST", desktopOne+"state", "{}", 400)
	f.panel("POST", desktopOne+"connection", `{"disconnected":null}`, 400)
	if len(f.z.history.Events) != 0 || current().Configured {
		t.Fatal("read or rejected save changed history")
	}
	value := strings.Replace(ownerChoice, `["task"]`, "[]", 1)
	saved := f.panel("POST", desktopOne+"settings", value, 200)["data"]
	view := f.detail("ws01")["compute"].(row)
	if !reflect.DeepEqual(view["localTaskDisabled"], []int{1}) || view["taskEnabled"] != true {
		t.Fatal(view)
	}
	if len(f.z.slots) != 0 {
		t.Fatal("editing a preference started a worker")
	}
	f.restart()
	if !reflect.DeepEqual(saved, current()) || f.z.manager.CanCollectStationJob("ws02", "ws01", 1) {
		t.Fatal("local refusal lost")
	}
	f.panel("POST", desktopOne+"settings", ownerChoice, 200)
	f.restart()
	if !slices.Equal(current().Status.Effective, []string{"task"}) || !f.z.manager.CanCollectStationJob("ws02", "ws01", 1) {
		t.Fatal(current())
	}
}

func TestDesktopStationStaleReport(t *testing.T) {
	f := collectionStart(t, false)
	f.panel("POST", desktopOne+"settings", strings.Replace(ownerChoice, "false", "true", 1), 200)
	const obs = `{"slots":[{"slot":1,"body":{"online":true,"paused":false,"version":"0.38.0","limit_mb":111,"workload":{"max_jobs":5,"cpu_percent":50,"memory_mb":2048,"running":[]}}}]}`
	s := telemetryAdmin(f, obs)
	if !s.Paused || !s.Online || len(s.Effective) != 0 || s.Workload == nil || s.Workload.MaxJobs != 2 || s.LimitMB == nil || *s.LimitMB != 9*1024 {
		t.Fatal(s)
	}
	f.panel("POST", desktopOne+"connection", `{"disconnected":true}`, 200)
	for i := 0; i < 2; i++ {
		s = telemetryAdmin(f, obs)
		if s.Online || len(s.Effective) != 0 || s.Workload != nil || s.LimitMB != nil || s.Stations[0].LimitMB != nil {
			t.Fatal("stale telemetry overrode local disconnect", s)
		}
		f.restart()
	}
}

func TestDesktopStationColdFolderLimits(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	base, err := f.z.manager.ComputeStatus("ws01")
	if err != nil || !reflect.DeepEqual(base, telemetryAdmin(f, "")) {
		t.Fatal("legacy stations acquired local fields", err)
	}
	f.panel("POST", desktopOne+"settings", ownerChoice, 200)
	f.send(collectionMsg("folder limits"), "forward")
	sent := tickSent(f)
	status := func(slot, code int, limit, used int64) {
		t.Helper()
		args := []string{"status", "--json"}
		if slot == 2 {
			args = []string{"--站", "2", "status", "--json"}
		}
		text := assistantStationOutput(f, sent, "pc-status", slot, code, args...)
		var st struct {
			Online bool   `json:"online"`
			Limit  *int64 `json:"limit_mb"`
			Used   int64  `json:"used_mb"`
		}
		if err := json.Unmarshal([]byte(text), &st); err != nil || st.Online != (code == 0) || st.Used != used ||
			(code == 0 && (st.Limit == nil || *st.Limit != limit)) || (code != 0 && st.Limit != nil) {
			t.Fatal(text, err)
		}
	}
	const stale = `{"slots":[{"slot":1,"body":{"online":true,"limit_mb":111,"used_mb":5}},{"slot":2,"body":{"online":true,"limit_mb":222,"used_mb":7}}]}`
	checkReport := func(s workspace.ComputeStatus, first, second int64) {
		t.Helper()
		if s.LimitMB == nil || *s.LimitMB != first || s.Stations[0].LimitMB == nil || *s.Stations[0].LimitMB != first ||
			s.Stations[1].LimitMB == nil || *s.Stations[1].LimitMB != second {
			t.Fatal("folder limits are per computer, with slot one projected at the top level", s)
		}
	}
	f.restart()
	cold := telemetryAdmin(f, "")
	if cold.LimitMB == nil || *cold.LimitMB != 9*1024 || cold.Stations[0].LimitMB == nil ||
		*cold.Stations[0].LimitMB != 9*1024 || cold.Stations[1].LimitMB != nil {
		t.Fatal(cold)
	}
	status(1, 0, 9*1024, 0)
	checkReport(telemetryAdmin(f, stale), 9*1024, 222)
	status(1, 0, 9*1024, 5)
	status(2, 0, 222, 7)
	const two = "/ws01/stations/2/"
	f.panel("POST", two+"settings", strings.Replace(ownerChoice, `"folder_gb":9`, `"folder_gb":12`, 1), 200)
	copy := cold
	f.z.applyDesktopReport(&copy)
	if cold.Stations[1].LimitMB != nil {
		t.Fatal("changed a previous observation")
	}
	checkReport(copy, 9*1024, 12*1024)
	checkReport(telemetryAdmin(f, stale), 9*1024, 12*1024)
	f.restart()
	status(1, 0, 9*1024, 5)
	status(2, 0, 12*1024, 7)
	f.panel("POST", two+"connection", `{"disconnected":true}`, 200)
	s := telemetryAdmin(f, stale)
	if s.LimitMB == nil || *s.LimitMB != 9*1024 || s.Stations[1].LimitMB != nil || s.Stations[1].Online {
		t.Fatal(s)
	}
	status(2, 3, 0, 0)
	if len(f.z.slots) != 0 {
		t.Fatal("query started a worker")
	}
}

func TestInventoryFlowAdmin(t *testing.T) {
	f := collectionStart(t, true)
	const src = `{"cpuCores":4,"meminfo":"MemTotal: 8388608 kB","netns":"ws03","listeners":"LISTEN 0 8 *:6768"}`
	send := func(again string) row {
		payload := `{"request":{"memoryMB":2048},"inventory":{"scans":[` + src + "," + again + `]}}`
		return f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"allocate"}, Payload: json.RawMessage(payload)}}, "admin")
	}
	if v := send("null"); v["code"] != 2 {
		t.Fatal(v)
	}
	if v := send(`{"netns":"ws03","exitCodes":{"ns:ws03":124}}`); v["code"] != 6 || v["step"] != "清点资源" {
		t.Fatal(v)
	}
	if v := send(`{"netns":"ws01"}`); v["code"] != 4 || len(f.z.history.Events) != 0 {
		t.Fatal(v)
	}
	v := send(src)
	if v["ok"] != true {
		t.Fatal(v)
	}
	record := v["data"].(workspace.Record)
	f.restart()
	loaded, ok := f.z.manager.Get("ws01")
	if !ok || loaded.Port != 6769 || record.Port != loaded.Port {
		t.Fatal(loaded)
	}
}

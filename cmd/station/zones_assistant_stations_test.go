package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/workspace"
)

func assistantStationOutput(f *collectionFlow, sent row, action string, slot, code int, args ...string) string {
	f.t.Helper()
	before, workers := len(f.z.history.Events), len(f.z.slots)
	got := f.send(pcObservation(sent, args...), action)
	text, ok := got["stdout"].(string)
	if got["work"] != f.z.work || got["slot"] != slot || got["exit_code"] != code || !ok || text == "" || strings.HasSuffix(text, "\n") {
		f.t.Fatalf("unexpected pc %v output: %v", args, got)
	}
	if action == "selected" {
		events := f.z.history.Events
		if len(events) != before+1 || !reflect.DeepEqual(events[before].Request, zoneInput{Op: "select", Slot: slot}) {
			f.t.Fatal("selection was not persisted as a single ordinary select")
		}
	} else if len(f.z.history.Events) != before {
		f.t.Fatal("read changed history")
	}
	if len(f.z.slots) != workers {
		f.t.Fatal("station inspection or choice created a worker")
	}
	return text
}

func TestAssistantStationsListAndSelect(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("list"), "forward")
	sent := tickSent(f)
	list := assistantStationOutput(f, sent, "pc-stations", 1, 0, "站")
	const expected = `本地算力站（单算力站模式：同一时间只用一台；这一套最多 3 台）
  1 号  一号  在线  ← 当前
  2 号  二号  在线
  3 号  （没有配对的电脑）
切换：pc 用 编号。切换后别的照常在线，切回来不用重新配置。`
	if list != expected {
		t.Fatalf("station list:\n%s", list)
	}
	// The global selector is parsed, then ignored by 站 and 用.
	before := assistantStationOutput(f, sent, "pc-stations", 1, 0, "--站", "3", "站", "--json")
	var inv struct {
		Mode         string
		Max, Current int
		Stations     []struct {
			Slot                                     int
			Paired, Current, Online, Paused, Expired bool
			Label                                    string
		}
	}
	if err := json.Unmarshal([]byte(before), &inv); err != nil || inv.Mode != "single" || inv.Max != 3 || inv.Current != 1 || len(inv.Stations) != 3 {
		t.Fatal(before, err)
	}
	for i, s := range inv.Stations {
		if s.Slot != i+1 || s.Current != (i == 0) || s.Paired != (i < 2) || s.Online != (i < 2) || s.Paused || s.Expired || s.Label != []string{"一号", "二号", ""}[i] {
			t.Fatal("bad station row", s)
		}
	}
	f.reject(pcObservation(sent, "--站", "2", "status"))
	if s := assistantStationOutput(f, sent, "selected", 2, 0, "--站", "3", "用", "2"); s != "已切换到2 号算力站（二号），之后的命令都发给它；1 号照常在线，切回来用 pc 用 1。" {
		t.Fatal(s)
	}
	f.restart()
	if s := assistantStationOutput(f, sent, "selected", 2, 0, "用", "2"); s != "现在用的就是2 号算力站（二号）" {
		t.Fatal(s)
	}
	f.restart()
	s := assistantStationOutput(f, sent, "pc-status", 2, 0, "status")
	if !strings.HasPrefix(s, "当前：2 号算力站（二号）（另有 1 号 已配对；pc 站 看全部，pc 用 编号 切换）\n本地算力站：在线") {
		t.Fatal(s)
	}
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	other := assistantStationOutput(f, sent, "pc-status", 1, 0, "--站", "1", "status", "--json", "--json")
	var state struct {
		Slot   int
		Mode   string
		Online bool
	}
	if err := json.Unmarshal([]byte(other), &state); err != nil || state.Slot != 1 || state.Mode != "multi" || !state.Online {
		t.Fatal(other, err)
	}
	if text := assistantStationOutput(f, sent, "pc-status", 1, 0, "--站", "1", "status"); !strings.HasPrefix(text, "这一条发给：1 号算力站（一号）（当前用的还是 2 号；pc 站 看全部）\n") {
		t.Fatal(text)
	}
	assistantStationOutput(f, sent, "pc-status", 2, 0, "status")
	if got := f.send(pcObservation(sent, "run", "自检"), "completed"); got["slot"] != 2 {
		t.Fatal("temporary query changed dispatch destination", got)
	}
}

func TestAssistantStationsOfflineAndBusy(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("offline"), "forward")
	sent := tickSent(f)
	table := []workspace.Station{{Slot: 1, Online: true, Paused: true, Jobs: []string{"running"}}, {Slot: 2}}
	f.send(zoneInput{Op: "stations", ID: "ws01", Mode: "single", Stations: &table}, "stations")
	list := assistantStationOutput(f, sent, "pc-stations", 1, 0, "站")
	if !strings.Contains(list, "一号  在线（已暂停）") || !strings.Contains(list, "二号  不在线") {
		t.Fatal(list)
	}
	f.reject(pcObservation(sent, "用", "2"))
	assistantStationOutput(f, sent, "pc-stations", 1, 0, "站")
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	text := assistantStationOutput(f, sent, "selected", 2, 0, "用", "2")
	if !strings.HasSuffix(text, "\n提醒：2 号现在不在线（电脑没开机、没联网，或主人断开了）") {
		t.Fatal(text)
	}
	f.restart()
	out := assistantStationOutput(f, sent, "pc-status", 2, 3, "status", "--json")
	var st map[string]any
	if err := json.Unmarshal([]byte(out), &st); err != nil || st["online"] != false {
		t.Fatal(out, err)
	}
	f.reject(pcObservation(sent, "run", "自检"))
	assistantStationOutput(f, sent, "selected", 1, 0, "用", "1")
}

func TestAssistantStationsAuthorization(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("authorization"), "forward")
	sent := tickSent(f)
	n := len(f.z.history.Events)
	f.reject(zoneInput{Op: "pc-stations"})
	f.reject(zoneInput{Op: "pc-status", Mode: "json"})
	for _, args := range [][]string{
		{"站", "--json", "--json"}, {"站", "extra"}, {"status", "2"}, {"status", "--"}, {"用"}, {"用", "1", "--json"},
		{"用", "0"}, {"用", "01"}, {"用", "３"}, {"用", "3"}, {"--站", "0", "站"}, {"--站", "4", "用", "2"}, {"--站", "01", "status"},
	} {
		f.reject(pcObservation(sent, args...))
	}
	if len(f.z.history.Events) != n || len(f.z.slots) != 0 {
		t.Fatal("invalid arguments had side effects")
	}
	f.send(zoneInput{Op: "unlink"}, "unlinked")
	n = len(f.z.history.Events)
	for _, args := range [][]string{{"站"}, {"用", "2"}, {"status", "--json"}} {
		f.reject(pcObservation(sent, args...))
	}
	if len(f.z.history.Events) != n {
		t.Fatal("unauthorized command committed")
	}
	f.send(zoneInput{Op: "link"}, "linked")
	assistantStationOutput(f, sent, "pc-stations", 1, 0, "站")
	f.send(assistCommand(sent["id"].(string), "已结束"), "assistant")
	f.reject(pcObservation(sent, "用", "2"))
}

func TestAssistantStationsExpiry(t *testing.T) {
	f := collectionStart(t, false)
	f.send(zoneInput{Op: "admin", Admin: &adminInput{Argv: []string{"compute", "renew", "ws01"}, Payload: json.RawMessage(`{"slot":2,"days":1}`)}}, "admin")
	date := f.z.now.Add(24 * time.Hour).UTC().Format("2006-01-02")
	f.send(collectionMsg("before-expiry"), "forward")
	sent := tickSent(f)
	if list := assistantStationOutput(f, sent, "pc-stations", 1, 0, "站"); !strings.Contains(list, "二号  在线  到期 "+date) {
		t.Fatal(list)
	}
	f.send(assistCommand(sent["id"].(string), "完成"), "assistant")
	f.confirm(f.send(zoneInput{Op: "peek"}, "outbox"))
	for range 24 {
		f.send(zoneInput{Op: "advance", Seconds: 3600}, "flushed")
	}
	f.restart()
	f.send(collectionMsg("after-expiry"), "forward")
	second := tickSent(f)
	if list := assistantStationOutput(f, second, "pc-stations", 1, 0, "站"); !strings.Contains(list, "二号  已到期，请联系管理员续期") || strings.Contains(list, date) {
		t.Fatal(list)
	}
}

func TestAssistantStationsNoGrantAndNoPair(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("disabled"), "forward")
	sent := tickSent(f)
	f.panel("POST", "/ws01/compute/tiers", `{"tiers":[]}`, 200)
	out := assistantStationOutput(f, sent, "pc-status", 1, 0, "status", "--json")
	var st proto.PcStatus
	if err := json.Unmarshal([]byte(out), &st); err != nil || !st.Online || len(st.Effective) != 0 {
		t.Fatal("disabled tiers were restored", out, err)
	}
	f.reject(pcObservation(sent, "run", "自检"))
	f.panel("POST", "/ws01/compute/disconnect", "{}", 200)
	f.restart()
	list := assistantStationOutput(f, sent, "pc-stations", 1, 0, "站")
	if strings.Count(list, "没有配对的电脑") != 3 || strings.Contains(list, "二号") || strings.Contains(list, "切换：") {
		t.Fatal(list)
	}
	assistantStationOutput(f, sent, "pc-status", 1, 3, "status")
	f.reject(pcObservation(sent, "--站", "1", "status"))
	f.reject(pcObservation(sent, "用", "1"))
}

func TestAssistantStationsSeparateContacts(t *testing.T) {
	f := collectionStart(t, false)
	a := f.send(assistMessage("private", "@claude 私聊任务"), "forward")
	b := f.send(inflightGroupInput(), "forward")
	private := f.send(assistCommand(a["id"].(string), ""), "assistant")
	group := f.send(assistCommand(b["id"].(string), ""), "assistant")
	job := f.send(pcObservation(private, "run", "自检", "--bg"), "submitted")["job"].(string)
	for _, command := range []string{"站", "status"} {
		forged := pcObservation(group, command)
		forged.PC.Handle = private["handle"].(string)
		f.reject(forged)
		action := map[string]string{"站": "pc-stations", "status": "pc-status"}[command]
		out := assistantStationOutput(f, group, action, 1, 0, command, "--json")
		if strings.Contains(out, job) || strings.Contains(out, "私聊任务") || strings.Contains(out, "主控") {
			t.Fatal("another contact's job or peer exposed", out)
		}
	}
	f.send(pcObservation(private, "wait", job), "completed")
}

func TestAssistantStationsTelemetryPrivacy(t *testing.T) {
	f := collectionStart(t, false)
	// A real job may finish between two queries. This snapshot keeps a
	// foreign running job observable to the administrator throughout.
	s := telemetryAdmin(f, `{"slots":[{"slot":1,"body":{"online":true,"version":"1.6.7","queue":2,
		"since":"2023-11-14T22:00:00Z","rtt_ms":30,
		"last_xfer":{"kind":"get","bytes":1536,"ms":500,"at":"2023-11-14T22:12:00Z"},
		"workload":{"max_jobs":3,"cpu_percent":50,"memory_mb":2048,
		"running":[{"id":"aaaaaaaaaaaaaaaaaaaaaaaaaa","task":"文件校验","state":"running"}]}}}]}`)
	if s.Workload == nil || len(s.Workload.Running) != 1 {
		t.Fatal("fixture lacks a running job")
	}
	f.send(collectionMsg("telemetry"), "forward")
	sent := tickSent(f)
	out := assistantStationOutput(f, sent, "pc-status", 1, 0, "status", "--json")
	var view proto.PcStatus
	if err := json.Unmarshal([]byte(out), &view); err != nil || view.Workload == nil || view.Workload.MaxJobs != 3 ||
		view.Queue != 2 || view.Version != "1.6.7" || len(view.Workload.Running) != 0 {
		t.Fatal(out, err)
	}
	plain := assistantStationOutput(f, sent, "pc-status", 1, 0, "status")
	if strings.Contains(plain+out, "文件校验") || strings.Contains(plain+out, s.Workload.Running[0].ID) {
		t.Fatal("disclosed another turn's task")
	}
	if !strings.Contains(plain, "  资源上限：同时 3 个任务，CPU 50%，内存 2048 MiB") ||
		!strings.Contains(plain, "  连接：往返 30 毫秒，这次连上 13 分钟\n  最近一次大文件：从电脑取回 1.5 KB，3.0 KB/秒（1 分钟前）") {
		t.Fatal("missing or incorrect workload and transfer summary", plain)
	}
	if current := telemetryAdmin(f, ""); !reflect.DeepEqual(current.Workload, s.Workload) {
		t.Fatal("assistant query mutated the administrator's view")
	}
}

func TestAssistantStationsSeparateAllocations(t *testing.T) {
	f := collectionStart(t, false)
	f.send(collectionMsg("shared-id"), "forward")
	a := tickSent(f)
	assistantStationOutput(f, a, "selected", 2, 0, "用", "2")
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"工作乙"}`, "ws03")
	f.create(`{"name":"通讯乙","role":"comm","target":"ws03"}`, "ws04")
	stations := []workspace.Station{{Slot: 1, Label: "乙站", Online: true}, {Slot: 3, Label: "乙备用", Online: true}}
	f.send(zoneInput{Op: "stations", ID: "ws03", Stations: &stations}, "stations")
	f.send(collectionMsg("shared-id"), "forward")
	b := tickSent(f)
	f.reject(pcObservation(a, "站"))
	f.reject(pcObservation(a, "用", "1"))
	f.reject(pcObservation(b, "用", "2"))
	list := assistantStationOutput(f, b, "pc-stations", 1, 0, "站")
	if !strings.Contains(list, "乙站  在线  ← 当前") || !strings.Contains(list, "2 号  （没有配对的电脑）") || strings.Contains(list, "二号") {
		t.Fatal(list)
	}
	assistantStationOutput(f, b, "selected", 3, 0, "用", "3")
	f.restart()
	assistantStationOutput(f, b, "pc-status", 3, 0, "status")
	f.panel("POST", "/ws04/stop", "", 200)
	f.panel("POST", "/ws02/start", "", 200)
	f.send(zoneInput{Op: "use-comm", ID: "ws02"}, "using")
	f.reject(pcObservation(b, "status"))
	assistantStationOutput(f, a, "pc-status", 2, 0, "status")
}

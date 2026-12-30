package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
)

func TestPCDisplayEscapesAndSeparators(t *testing.T) {
	raw := "中,文:\u202e开\u0085\"\\\t\u007f <>"
	got := pcOutputJSON([]any{raw, []int{1, 2}, row{"label": "x,y:z"}})
	want := `["中,文:\u202e开\u0085\"\\\t\u007f <>", [1, 2], {"label": "x,y:z"}]`
	if got != want || !json.Valid([]byte(got)) || pcVisible(raw) != "中,文:?开?\"\\?? <>" {
		t.Fatal(got)
	}
}

func TestPCDisplayQuality(t *testing.T) {
	now := time.Date(2026, 2, 3, 12, 30, 0, 0, time.UTC)
	s := proto.PcStatus{RTTms: 2, LastXfer: &proto.XferStat{Kind: "get", Bytes: 1073741824, Ms: 2000, At: "unknown"}}
	for sec, want := range map[int64]string{-1: "刚连上", 59: "刚连上", 60: "这次连上 1 分钟", 3599: "这次连上 59 分钟", 3600: "这次连上 1 小时", 3660: "这次连上 1 小时 1 分钟", 86400: "这次连上 1 天", 99720: "这次连上 1 天 3 小时"} {
		s.Since = now.Add(-time.Duration(sec) * time.Second).Format(time.RFC3339)
		got := pcQuality(s, now)
		if len(got) != 2 || got[0] != "  连接：往返 2 毫秒，"+want || got[1] != "  最近一次大文件：从电脑取回 1.0 GB，512.0 MB/秒（时间不明）" {
			t.Error(sec, got)
		}
	}
	s.Since, s.LastXfer.Ms, s.RTTms = "unknown", 0, 0
	if len(pcQuality(s, now)) != 0 {
		t.Fatal("invalid quality data was displayed")
	}
}

func TestPCDisplayTiersAndGuest(t *testing.T) {
	on, off := true, false
	s := proto.PcStatus{Server: []string{"task", "script", "native"}, Set: []string{"task", "native"}, Station: []string{"task"},
		Paused: true, VMState: "configuring", VMDesktopConnected: &on, VMWebSharing: &off, Version: "v\u202e1", Reason: "x\ny"}
	want := []string{
		"本地算力站：在线（已暂停）",
		"  版本：v?1",
		"  ① 固定任务：没开（暂停中）",
		"  ② 受控程序：没开（这一套没开）",
		"  ③ 原生运行：没开（电脑上没同意）",
		"  Linux 虚拟机：正在同步隔离区设置",
		"  虚拟机桌面：已连接桌面",
		"  经 VPS 访问虚拟机网页服务：主人已关闭",
		"  说明：x?y"}
	if got := pcDescribe(s, time.Time{}); got != strings.Join(want, "\n") {
		t.Fatal(got)
	}
}

func TestPCDisplaySupervisorLiveStation(t *testing.T) {
	p := newTestSupervisor(t, false)
	id := supervisedStep(t, p, collectionMsg("monitor"), "forward")["id"].(string)
	sent := supervisedStep(t, p, assistCommand(id, ""), "assistant")
	supervisedStep(t, p, pcObservation(sent, "用", "2"), "selected")
	job := supervisedStep(t, p, pcObservation(sent, "run", "自检", "--bg"), "submitted")["job"].(string)
	for i := 0; i < 2; i++ {
		before := p.committed
		list := supervisedStep(t, p, pcObservation(sent, "站", "--json"), "pc-stations")["stdout"].(string)
		status := supervisedStep(t, p, pcObservation(sent, "status", "--json"), "pc-status")["stdout"].(string)
		var report struct {
			proto.PcStatus
			Slot int `json:"slot"`
		}
		var table pcInventory
		if json.Unmarshal([]byte(list), &table) != nil || table.Current != 2 || len(table.Stations) < 2 || !table.Stations[1].Online ||
			json.Unmarshal([]byte(status), &report) != nil || report.Slot != 2 || !report.Online || report.Version == "" || strings.Contains(list+status, job) || p.committed != before {
			t.Fatal(i, list, status)
		}
		if i == 0 {
			supervisedStep(t, p, zoneInput{Op: "restart-workspace"}, "restarted")
		}
	}
	supervisedStep(t, p, pcObservation(sent, "wait", job), "completed")
}

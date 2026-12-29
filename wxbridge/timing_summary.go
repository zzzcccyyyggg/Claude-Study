package wxbridge

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// QueueCount keeps the configured target order in the bridge summary.
type QueueCount struct {
	Target string
	Count  int
}

// BridgeSummary is a display-only view. It contains no request bodies,
// attachment names, user identities or commands.
type BridgeSummary struct {
	State, Current  string
	Queues          []QueueCount
	Pending         int
	LastIn, LastOut time.Time
	Notes           []string
	Timing          *Timing
}

var timingStates = map[string]string{
	"starting": "启动中", "running": "运行中", "paused": "人工模式", "off": "已被管理员关闭",
	"no-window": "找不到微信窗口", "logged-out": "微信已掉线，等你扫码", "needs-calibration": "微信窗口不在原位",
	"wrong-chat": "切不到主控对话", "not-ready": "没连上工作区", "diag": "让给诊断了",
}

var timingNotes = map[string]string{
	"send-failed":    "有话没能发到微信（全文在通讯区 unsent/）",
	"send-unsure":    "有话不确定发出去没有",
	"send-dropped":   "有话的收信人已不在名单里，没发",
	"lost-alignment": "画面对不上，可能漏了消息",
	"handle-error":   "处理消息时出了意外",
	"contacts-bad":   "管理页面的微信号名单读不懂，只认了一个号",
	"loop-error":     "主循环出了意外（已接着跑）",
	"disk-low":       "通讯区的磁盘快满了",
	"restarted":      "微信桥处理消息时意外停过（多半是通讯区内存不够被系统停掉）",
}

func timingLabel(labels map[string]string, code string) string {
	if s, ok := labels[code]; ok {
		return s
	}
	// A future short status code may be displayed. Never echo raw errors.
	if code == "" || len(code) > 40 {
		return "未知"
	}
	for _, r := range code {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return "未知"
		}
	}
	return code
}

func timingAgo(now, then time.Time) string {
	if then.IsZero() || int64(timingWall(then)) == 0 {
		return "还没有"
	}
	// Last receipt times use the stored integer wall timestamp.
	minutes := math.Floor((timingWall(now) - math.Trunc(timingWall(then))) / 60)
	return fmt.Sprintf("%d 分钟前", int64(minutes))
}

// Text formats the ordered queues, most recent three diagnostics and the
// last confirmed measurement. No clock is consulted outside the caller.
func (s BridgeSummary) Text(now time.Time) string {
	queue := make([]string, 0, len(s.Queues))
	for _, q := range s.Queues {
		queue = append(queue, fmt.Sprintf("%s %d", q.Target, q.Count))
	}
	text := fmt.Sprintf("微信桥：%s；当前目标 %s；排队 %s；待发回 %d 条；上次收到 %s，上次发出 %s",
		timingLabel(timingStates, s.State), s.Current, strings.Join(queue, "、"), s.Pending, timingAgo(now, s.LastIn), timingAgo(now, s.LastOut))
	if len(s.Notes) > 0 {
		var recent []string
		for _, code := range s.Notes[max(0, len(s.Notes)-3):] {
			recent = append(recent, timingLabel(timingNotes, code))
		}
		text += "；最近的问题：" + strings.Join(recent, "、")
	}
	return text + s.Timing.Suffix()
}

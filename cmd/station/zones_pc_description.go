package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"wscompute/proto"
)

func pcSpan(seconds int64) string {
	minutes := seconds / 60
	switch {
	case minutes < 1:
		return "不到 1 分钟"
	case minutes < 60:
		return fmt.Sprintf("%d 分钟", minutes)
	case minutes < 1440:
		span := fmt.Sprintf("%d 小时", minutes/60)
		if minutes%60 != 0 {
			span += fmt.Sprintf(" %d 分钟", minutes%60)
		}
		return span
	default:
		span := fmt.Sprintf("%d 天", minutes/1440)
		if h := minutes / 60 % 24; h != 0 {
			span += fmt.Sprintf(" %d 小时", h)
		}
		return span
	}
}

func pcSize(n float64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", int64(n))
	}
	for _, unit := range []string{"KB", "MB", "GB", "TB"} {
		n /= 1024
		if n < 1024 || unit == "TB" {
			return fmt.Sprintf("%.1f %s", n, unit)
		}
	}
	return "?"
}

func pcQuality(s proto.PcStatus, now time.Time) []string {
	var lines, parts []string
	if s.RTTms > 0 {
		parts = append(parts, fmt.Sprintf("往返 %d 毫秒", s.RTTms))
	}
	if at, e := time.Parse(time.RFC3339, s.Since); e == nil {
		d := now.Unix() - at.Unix()
		if d < 60 {
			parts = append(parts, "刚连上")
		} else {
			parts = append(parts, "这次连上 "+pcSpan(d))
		}
	}
	if len(parts) > 0 {
		lines = append(lines, "  连接："+strings.Join(parts, "，"))
	}
	if x := s.LastXfer; x != nil && x.Bytes > 0 && x.Ms > 0 && (x.Kind == "put" || x.Kind == "get") {
		verb := "放到电脑上"
		if x.Kind == "get" {
			verb = "从电脑取回"
		}
		age := "时间不明"
		if at, e := time.Parse(time.RFC3339, x.At); e == nil {
			d := now.Unix() - at.Unix()
			if d < 60 {
				age = "刚才"
			} else {
				age = pcSpan(d) + "前"
			}
		}
		rate := float64(x.Bytes) * 1000 / float64(x.Ms)
		lines = append(lines, fmt.Sprintf("  最近一次大文件：%s %s，%s/秒（%s）", verb, pcSize(float64(x.Bytes)), pcSize(math.Floor(rate)), age))
	}
	return lines
}

func pcTier(s proto.PcStatus, key string) string {
	var why string
	switch {
	case slices.Contains(s.Effective, key):
		return "开着"
	case !slices.Contains(s.Server, key):
		why = "这台服务器安装时没开"
	case !slices.Contains(s.Set, key):
		why = "这一套没开"
	case !slices.Contains(s.Station, key):
		why = "电脑上没同意"
	case s.Paused:
		why = "暂停中"
	default:
		why = "没开"
	}
	return "没开（" + why + "）"
}

func pcDescribe(s proto.PcStatus, now time.Time) string {
	lines := []string{"本地算力站：在线"}
	if s.Paused {
		lines[0] += "（已暂停）"
	}
	if s.Version != "" {
		lines = append(lines, "  版本："+pcVisible(s.Version))
	}
	lines = append(lines, "  ① 固定任务："+pcTier(s, "task"), "  ② 受控程序："+pcTier(s, "script"), "  ③ 原生运行："+pcTier(s, "native"))
	if s.Queue > 0 {
		lines = append(lines, fmt.Sprintf("  排队的活：%d", s.Queue))
	}
	if s.LimitMB > 0 {
		lines = append(lines, fmt.Sprintf("  文件夹：已用 %d MB，上限 %d MB", s.UsedMB, s.LimitMB))
	}
	if w := s.Workload; w != nil {
		lines = append(lines, fmt.Sprintf("  资源上限：同时 %d 个任务，CPU %d%%，内存 %d MiB", w.MaxJobs, w.CPUPercent, w.MemoryMB))
	}
	if state := map[string]string{"off": "已关机", "starting": "正在开机", "configuring": "正在同步隔离区设置", "running": "运行中", "stopping": "正在关机", "error": "出错，请查看算力站设置页面"}[s.VMState]; state != "" {
		lines = append(lines, "  Linux 虚拟机："+state)
	}
	if s.VMDesktopConnected != nil {
		msg := "无桌面连接"
		if *s.VMDesktopConnected {
			msg = "已连接桌面"
		}
		lines = append(lines, "  虚拟机桌面："+msg)
	}
	if s.VMWebSharing != nil {
		msg := "主人已关闭"
		if *s.VMWebSharing {
			msg = "主人已允许"
		}
		lines = append(lines, "  经 VPS 访问虚拟机网页服务："+msg)
	}
	lines = append(lines, pcQuality(s, now)...)
	if s.Reason != "" {
		lines = append(lines, "  说明："+pcVisible(s.Reason))
	}
	return strings.Join(lines, "\n")
}

func pcUnsafe(r rune) bool {
	return r < 0x20 || r >= 0x7f && r <= 0x9f || r == 0x200e || r == 0x200f ||
		r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}

func pcVisible(s string) string {
	return strings.Map(func(r rune) rune {
		if pcUnsafe(r) {
			return '?'
		}
		return r
	}, s)
}

// Match the client's json.dumps separators without changing punctuation in
// values. C1 and bidi formatting characters must remain escaped in stdout.
func pcOutputJSON(value any) string {
	var raw bytes.Buffer
	enc := json.NewEncoder(&raw)
	enc.SetEscapeHTML(false)
	if enc.Encode(value) != nil {
		return ""
	}
	var out strings.Builder
	quoted, escaped := false, false
	for _, r := range strings.TrimSuffix(raw.String(), "\n") {
		if pcUnsafe(r) {
			fmt.Fprintf(&out, "\\u%04x", r)
			continue
		}
		out.WriteRune(r)
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case !quoted && (r == ',' || r == ':'):
			out.WriteByte(' ')
		}
	}
	return out.String()
}

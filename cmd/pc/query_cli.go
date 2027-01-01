package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wscompute/proto"
)

const pcHelp = `用法：pc [--站 编号] 命令 [参数…]
  pc status [--json]       查看本地算力站的连接状态和权限
  pc 站 [--json]           查看算力站
  pc 用 编号               记住要用的算力站（1、2、3）
  pc tasks                 列出固定任务
  pc run 任务 [参数…] [--bg]  提交固定任务
  pc jobs                  查看任务列表
  pc wait 编号             等待任务
  pc cancel 编号           取消任务
  pc vm 放|取|打开           与虚拟机互传文件或在其桌面打开回环地址
  其他命令有 ls、du、mv、rm、put、get、sync、port、toolchain、script、exec。
  --站 只影响本次命令，优先于 PC_STATION。退出码 0 表示成功，1 表示失败，2 表示用法不对，3 表示离线。`

// Bound display strings by Unicode characters, as the Python client does.
func pcDisplay(text string, limit int) string {
	for i := range text {
		if limit == 0 {
			text = text[:i]
			break
		}
		limit--
	}
	return safeScriptText(text)
}

const noLocalCompute = "这一套没有本地算力站（服务器安装时没选，或这一套还没配对）"

func statusDirectoryPresent(path string) bool {
	// Preserve the existing diagnostic for malformed socket paths.
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return true
	}
	dir, err := os.Stat(filepath.Dir(path))
	return err == nil && dir.IsDir()
}

func (r stationRoute) printUnavailableStatus(jsonOut bool) error {
	message := "本地算力站不在线（电脑没开机、没联网，或还没配对）"
	if s := r.row(r.target); s.Expired {
		date := ""
		if s.Expires != nil {
			date = (*s.Expires)[:10]
		}
		message = fmt.Sprintf("%s已到期（%s），请联系管理员续期", r.name(r.target), date)
	} else if r.paired > 1 {
		message = r.name(r.target) + "不在线（电脑没开机、没联网，或主人断开了；pc 站 看别的台）"
	}
	return printStatusReason(message, jsonOut)
}

func printStatusReason(message string, jsonOut bool) error {
	if jsonOut {
		if err := printJSON(proto.PcStatus{Online: false, Reason: message}); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintln(os.Stdout, message); err != nil {
		return err
	}
	return reportedExit(3)
}

func (r stationRoute) runStatus(c *client, jsonOut bool) error {
	var s *proto.PcStatus
	if err := c.timedCall("status", nil, &s); err != nil {
		var remote *remoteError
		if pcConnectionLost(err) {
			return r.printUnavailableStatus(jsonOut)
		}
		if !errors.As(err, &remote) || remote.Code != "busy" {
			return errors.New("本地算力站回复不对，稍后再试")
		}
		message := pcDisplay(remote.Msg, 200)
		if message == "" {
			message = "网关正忙，请稍后再试"
		}
		if !jsonOut {
			return &remoteError{Code: remote.Code, Msg: message}
		}
		if err := printJSON(map[string]string{"error": "busy", "reason": message}); err != nil {
			return err
		}
		return reportedExit(1)
	}
	if s == nil {
		return errors.New("本地算力站回复不对，稍后再试")
	}
	if jsonOut {
		var output any = s
		if r.published {
			output = struct {
				*proto.PcStatus
				Slot int    `json:"slot"`
				Mode string `json:"mode"`
			}{s, r.target, r.Mode}
		}
		if err := printJSON(output); err != nil {
			return err
		}
	} else {
		if r.paired > 1 {
			if r.target != r.Current {
				fmt.Printf("这一条发给：%s（当前用的还是 %d 号；pc 站 看全部）\n", r.name(r.target), r.Current)
			} else {
				var others []string
				for _, row := range r.Stations {
					if row.Paired && row.Slot != r.target {
						others = append(others, fmt.Sprintf("%d 号", row.Slot))
					}
				}
				fmt.Printf("当前：%s（另有 %s 已配对；pc 站 看全部，pc 用 编号 切换）\n", r.name(r.target), strings.Join(others, "、"))
			}
		}
		if _, err := fmt.Fprintln(os.Stdout, statusText(*s)); err != nil {
			return err
		}
	}
	if !s.Online {
		return reportedExit(3)
	}
	return nil
}

func statusTier(s proto.PcStatus, key string) string {
	var reason string
	switch {
	case contains(s.Effective, key):
		return "开着"
	case !contains(s.Server, key):
		reason = "这台服务器安装时没开"
	case !contains(s.Set, key):
		reason = "这一套没开"
	case !contains(s.Station, key):
		reason = "电脑上没同意"
	case s.Paused:
		reason = "暂停中"
	default:
		reason = "没开"
	}
	return "没开（" + reason + "）"
}

func statusText(s proto.PcStatus) string {
	if !s.Online {
		return "本地算力站不在线"
	}
	lines := []string{"本地算力站：在线"}
	if s.Paused {
		lines[0] += "（已暂停）"
	}
	if s.Version != "" {
		lines = append(lines, "  版本："+safeScriptText(s.Version))
	}
	lines = append(lines, "  ① 固定任务："+statusTier(s, "task"),
		"  ② 受控程序："+statusTier(s, "script"), "  ③ 原生运行："+statusTier(s, "native"))
	if s.Queue > 0 {
		lines = append(lines, fmt.Sprintf("  排队的活：%d", s.Queue))
	}
	if s.LimitMB > 0 {
		lines = append(lines, fmt.Sprintf("  文件夹：已用 %d MB，上限 %d MB", s.UsedMB, s.LimitMB))
	}
	if w := s.Workload; w != nil && w.MaxJobs >= 1 && w.MaxJobs <= 16 &&
		w.CPUPercent >= 10 && w.CPUPercent <= 100 && w.MemoryMB >= 512 && w.MemoryMB <= 1<<20 {
		lines = append(lines, fmt.Sprintf("  资源上限：同时 %d 个任务，CPU %d%%，内存 %d MiB", w.MaxJobs, w.CPUPercent, w.MemoryMB))
	}
	states := map[string]string{
		"off": "已关机", "starting": "正在开机", "configuring": "正在同步隔离区设置",
		"running": "运行中", "stopping": "正在关机", "error": "出错，请查看算力站设置页面",
	}
	if label := states[s.VMState]; label != "" {
		lines = append(lines, "  Linux 虚拟机："+label)
	}
	if s.VMDesktopConnected != nil {
		label := "无桌面连接"
		if *s.VMDesktopConnected {
			label = "已连接桌面"
		}
		lines = append(lines, "  虚拟机桌面："+label)
	}
	if s.VMWebSharing != nil {
		label := "主人已关闭"
		if *s.VMWebSharing {
			label = "主人已允许"
		}
		lines = append(lines, "  经 VPS 访问虚拟机网页服务："+label)
	}
	lines = append(lines, statusQuality(s, time.Now())...)
	if s.Reason != "" {
		lines = append(lines, "  说明："+safeScriptText(s.Reason))
	}
	return strings.Join(lines, "\n")
}

func statusSpan(seconds int64) string {
	minutes := seconds / 60
	if minutes < 1 {
		return "不到 1 分钟"
	}
	if minutes < 60 {
		return fmt.Sprintf("%d 分钟", minutes)
	}
	first, rest, unit, subunit := minutes/60, minutes%60, "小时", "分钟"
	if first >= 24 {
		first, rest, unit, subunit = first/24, first%24, "天", "小时"
	}
	text := fmt.Sprintf("%d %s", first, unit)
	if rest != 0 {
		text += fmt.Sprintf(" %d %s", rest, subunit)
	}
	return text
}

func statusSize(n float64) string {
	if n < 1024 {
		return fmt.Sprintf("%.0f B", n)
	}
	for _, unit := range []string{"KB", "MB", "GB", "TB"} {
		n /= 1024
		if n < 1024 || unit == "TB" {
			return fmt.Sprintf("%.1f %s", n, unit)
		}
	}
	return "?"
}

func statusQuality(s proto.PcStatus, now time.Time) []string {
	var lines, connection []string
	if s.RTTms > 0 {
		connection = append(connection, fmt.Sprintf("往返 %d 毫秒", s.RTTms))
	}
	if at, err := time.Parse(time.RFC3339, s.Since); err == nil {
		text := "刚连上"
		if seconds := now.Unix() - at.Unix(); seconds >= 60 {
			text = "这次连上 " + statusSpan(seconds)
		}
		connection = append(connection, text)
	}
	if len(connection) != 0 {
		lines = append(lines, "  连接："+strings.Join(connection, "，"))
	}
	if x := s.LastXfer; x != nil && x.Bytes > 0 && x.Ms > 0 && (x.Kind == "put" || x.Kind == "get") {
		verb := "放到电脑上"
		if x.Kind == "get" {
			verb = "从电脑取回"
		}
		age := "时间不明"
		if at, err := time.Parse(time.RFC3339, x.At); err == nil {
			age = "刚才"
			if seconds := now.Unix() - at.Unix(); seconds >= 60 {
				age = statusSpan(seconds) + "前"
			}
		}
		speed := math.Floor(float64(x.Bytes) * 1000 / float64(x.Ms))
		lines = append(lines, fmt.Sprintf("  最近一次大文件：%s %s，%s/秒（%s）", verb, statusSize(float64(x.Bytes)), statusSize(speed), age))
	}
	return lines
}

package station

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"
)

// VMUI is a serialized, in-memory UI fixture. No HTTP server, authentication,
// real identities, VM process or OS-level control is present. The owner supplies
// current usage and station state independently of the submitted request.
type VMUI struct {
	Power           *Power
	Status          Status
	Activity        GuestActivity
	Supported       []string
	DesktopBusy     bool
	Work            []ControlActivity
	connectionEpoch uint64
}
type VMUIReply struct {
	Status int
	Header map[string]string
	Body   []byte
}

func uiError(code int, message string) VMUIReply {
	return VMUIReply{code, map[string]string{"Content-Type": "text/plain; charset=utf-8"}, []byte(message)}
}
func uiJSON(v any) VMUIReply {
	data, e := json.Marshal(v)
	if e != nil {
		return uiError(500, "无法读取虚拟机状态")
	}
	return VMUIReply{200, map[string]string{"Content-Type": "application/json"}, data}
}

// app.js sends exactly one JSON object for each of these actions. Reject
// duplicate keys, null, case aliases, unknown fields and trailing values.
func uiObject(body []byte, fields map[string]any) bool {
	if len(body) > 4096 || !utf8.Valid(body) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if tok, e := d.Token(); e != nil || tok != json.Delim('{') {
		return false
	}
	for d.More() {
		tok, e := d.Token()
		if e != nil {
			return false
		}
		key, ok := tok.(string)
		if !ok {
			return false
		}
		dst, ok := fields[key]
		if !ok {
			return false
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil || string(raw) == "null" || json.Unmarshal(raw, dst) != nil {
			return false
		}
		delete(fields, key)
	}
	if tok, e := d.Token(); e != nil || tok != json.Delim('}') {
		return false
	}
	_, e := d.Token()
	return e == io.EOF
}
func (ui *VMUI) status() (Status, Settings, []string) {
	s := ui.Status
	cfg := ui.Power.limits
	cfg.Tiers = append([]string{}, cfg.Tiers...)
	cfg.Paused = cfg.Paused || s.Paused
	supported := preferenceSupport(ui.Supported)
	// Older VM fixtures supplied only Effective on the initial observation.
	// Keep their compatibility fallback here, outside the policy API.
	if s.Allowed == nil {
		s.Allowed = ui.Status.Effective
	}
	return cfg.PreferenceStatus(s, supported), cfg, supported
}

// Use the VM-related subset of station.UIState from layouts.json. app.js
// also reads folder, supported, settings and log on every full-page render.
func (ui *VMUI) state() VMUIReply {
	p := ui.Power
	h := p.profile.Host
	s, cfg, supported := ui.status()
	v := p.View(ui.Activity)
	limits := cfg.Limits(h.MemoryMB, h.CPUCount)
	high := (Settings{MaxJobs: 16, MemoryMB: 1 << 30}).Limits(h.MemoryMB, h.CPUCount)
	fields := map[string]any{
		"platform": "windows", "status": s, "settings": cfg, "limits": limits, "supported": supported,
		"cpu_count": h.CPUCount, "jobs_max": high.MaxJobs, "memory_max_mb": high.MemoryMB, "memory_total_mb": h.MemoryMB,
		"vm_state": v.State, "log": []string{}, "activity": append([]ControlActivity{}, ui.Work...),
		"folder": map[string]any{"known": false, "free": h.FreeBytes, "used": 0, "limit": int64(limits.FolderGB) * gib},
	}
	if v.Jobs > 0 {
		fields["vm_jobs"] = v.Jobs
	}
	if v.RunningMemoryMB > 0 {
		fields["vm_memory_mb"] = v.RunningMemoryMB
	}
	if v.CPUs > 0 {
		fields["vm_cpus"] = v.CPUs
	}
	return uiJSON(fields)
}

func (ui *VMUI) config(body []byte) VMUIReply {
	var q VMResourcePatch
	if !uiObject(body, map[string]any{"desktop_geometry": &q.DesktopGeometry, "desktop_dpi": &q.DesktopDPI, "memory_mb": &q.MemoryMB, "disk_gb": &q.DiskGB, "idle_minutes": &q.IdleMinutes}) {
		return uiError(400, "虚拟机配置参数无效")
	}
	p := ui.Power
	v := p.View(ui.Activity)
	if n := q.MemoryMB; n != nil && (*n < MinGuestMB || *n > v.MaxMemoryMB) {
		maxGB := strconv.FormatFloat(float64(v.MaxMemoryMB)/1024, 'f', -1, 64)
		return uiError(400, "请输入 1 到 "+maxGB+" 之间的内存值，精确到整 MB。")
	}
	if n := q.DiskGB; n != nil && (*n < v.MinDiskGB || *n > v.MaxDiskGB) {
		return uiError(400, fmt.Sprintf("工作盘上限请填 %d 到 %d 的整数。", v.MinDiskGB, v.MaxDiskGB))
	}
	if e := p.Save(q, ui.Activity); e != nil {
		return uiError(400, e.Error())
	}
	return uiJSON(p.View(ui.Activity))
}

// Handle maps the desktop settings page's VM requests to Power. The
// caller may use Power.BeginManual to represent an already in-flight boot.
func (ui *VMUI) Handle(now time.Time, method, path string, body []byte) VMUIReply {
	return ui.HandleContext(context.Background(), now, method, path, body)
}

// HandleContext is the cancellable UI path. It keeps the ordinary Handle
// wrapper as an offline convenience while allowing an explicitly attached
// VMLifecycle to receive the same cancellation boundary as the caller.
func (ui *VMUI) HandleContext(ctx context.Context, now time.Time, method, path string, body []byte) VMUIReply {
	if ui == nil || ui.Power == nil {
		return uiError(503, "算力站没有响应")
	}
	allowed := "POST"
	switch path {
	case "/api/state":
		allowed = "GET"
	case "/api/vm/config":
		allowed = "GET, POST"
	case "/api/vm/start", "/api/vm/stop", "/api/vm/restart", "/api/settings", "/api/connection":
	default:
		return uiError(404, "没有这个操作")
	}
	if method == "GET" && allowed != "POST" {
		if len(body) != 0 {
			return uiError(400, "读取状态时不应提交参数")
		}
		if path == "/api/state" {
			return ui.state()
		}
		return uiJSON(ui.Power.View(ui.Activity))
	}
	if method != "POST" || allowed == "GET" {
		reply := uiError(405, "请求方式不正确")
		reply.Header["Allow"] = allowed
		return reply
	}
	if path == "/api/settings" || path == "/api/connection" {
		return ui.controlContext(ctx, now, path, body)
	}
	if path == "/api/vm/config" {
		return ui.config(body)
	}
	action := path[len("/api/vm/"):]
	confirm := false
	fields := map[string]any{}
	if action != "start" {
		fields["confirm"] = &confirm
	}
	if !uiObject(body, fields) {
		return uiError(400, "开关机参数无效")
	}
	if action == "restart" && ui.DesktopBusy {
		return uiError(409, "正在安装桌面，请等安装完成后再重启。")
	}
	s, cfg, _ := ui.status()
	access := ManualAccess{Online: s.Online, Disconnected: cfg.Disconnected, NativeEffective: slices.Contains(s.Effective, "native")}
	if _, e := ui.Power.ManualContext(ctx, now, action, confirm, access, ui.Activity); e != nil {
		if NeedsVMConfirmation(e) {
			r := uiError(409, "正在使用虚拟机的任务、文件传输或网页连接会中断。")
			r.Header["X-VM-Confirm"] = "required"
			return r
		}
		if action == "start" && !s.Online {
			return uiError(409, "连上服务器以后才能开机。")
		}
		if action == "start" && cfg.Paused {
			return uiError(409, "暂停干活时不能开机。")
		}
		if action == "start" && !access.NativeEffective {
			return uiError(409, "隔离区管理员也打开 ③ 以后才能开机。")
		}
		return uiError(409, e.Error())
	}
	if action != "start" {
		ui.Activity = GuestActivity{}
		ui.dropNativeWork()
	}
	if action == "restart" {
		return uiJSON(ui.Power.View(ui.Activity))
	}
	return ui.state()
}

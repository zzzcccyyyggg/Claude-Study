package station

import (
	"crypto/rand"
	"slices"
	"time"
	"unicode"
)

// Viewer models one operator window. Calls are serialized by the same owner
// as VMUI. The only handles are local fixture labels. There is no listener,
// browser, terminal, input device, or guest transport.
type Viewer struct {
	Unsupported     bool // synthetic guest lacks the viewer capability
	RootUnavailable bool // synthetic guest lacks the required kernel protection
	window          *viewerWindow
}

type viewerWindow struct {
	owner                    *Power
	boot, manual, connection uint64
	initial, session         string
	last                     time.Time
	tabs                     map[string]viewerTab
}

type viewerDisplay struct {
	Geometry string `json:"geometry"`
	DPI      string `json:"dpi"`
}

type viewerTab struct {
	kind, size string
	display    viewerDisplay
	expires    time.Time
	connected  bool
}

func viewerReady(ui *VMUI) bool {
	if ui == nil || ui.Power == nil || ui.Power.State() != "running" {
		return false
	}
	s, _, _ := ui.status()
	return slices.Contains(s.Effective, "native")
}

// Sync is also called before each simulated event. The original sweeps on a
// timer. Here the fixture supplies the clock, including idle periods.
// The return value is the desktop-connected flag, independent of terminal tabs.
func (v *Viewer) Sync(now time.Time, ui *VMUI, m *Maintenance) bool {
	w := v.window
	if w == nil {
		return false
	}
	if v.Unsupported || !viewerReady(ui) || w.owner != ui.Power ||
		w.manual != ui.Power.manualSeq || w.boot != ui.Power.bootSeq || w.connection != ui.ConnectionEpoch() {
		v.window = nil
		return false
	}
	desktop := false
	for key, tab := range w.tabs {
		if !tab.connected && !now.Before(tab.expires) {
			delete(w.tabs, key)
			continue
		}
		if tab.kind == "desk" {
			if m == nil || !m.desktopReady || m.desktopSeq == w.boot {
				delete(w.tabs, key)
				continue
			}
			desktop = desktop || tab.connected
		}
		if tab.connected {
			ui.Power.Touch(now)
		}
	}
	if len(w.tabs) == 0 && now.Sub(w.last) > 2*time.Minute {
		v.window = nil
	}
	return desktop
}

// Handle accepts the operator request and, separately, the viewer page's
// POSTs. key represents the X-Viewer field in the in-memory page fixture.
// Only the operator request belongs to the station settings UI.
func (v *Viewer) Handle(now time.Time, ui *VMUI, m *Maintenance, method, path, key string, body []byte) VMUIReply {
	v.Sync(now, ui, m)
	switch path {
	case "/api/vm/viewer", "/claim", "/ping", "/display", "/ticket", "/text", "/close":
	default:
		return uiError(404, "没有这个操作")
	}
	if method != "POST" {
		r := uiError(405, "请求方式不正确")
		r.Header["Allow"] = "POST"
		return r
	}
	w := v.window
	switch path {
	case "/api/vm/viewer":
		if !uiObject(body, nil) {
			return uiError(400, "查看请求无效")
		}
		if !viewerReady(ui) {
			return uiError(409, "请先连接隔离区、启用③并启动虚拟机")
		}
		if v.Unsupported {
			return uiError(409, "当前系统盘不支持桌面查看")
		}
		if w != nil {
			return uiError(409, "专用查看窗口已打开")
		}
		v.window = &viewerWindow{owner: ui.Power, boot: ui.Power.bootSeq, manual: ui.Power.manualSeq, connection: ui.ConnectionEpoch(),
			initial: rand.Text(), last: now, tabs: make(map[string]viewerTab)}
		return uiJSON(map[string]string{"url": "about:blank#" + v.window.initial})
	case "/claim":
		if w == nil || key == "" || key != w.initial {
			return uiError(403, "查看链接已过期")
		}
		if !uiObject(body, nil) {
			return uiError(400, "查看请求无效")
		}
		w.initial, w.session, w.last = "", rand.Text(), now
		return uiJSON(map[string]string{"session": w.session})
	}
	if w == nil || key == "" || key != w.session {
		return uiError(403, "这个查看窗口已经过期")
	}
	w.last = now
	switch path {
	case "/display":
		return viewerScreen(ui, body)
	case "/ticket":
		return v.ticket(now, ui, m, body)
	case "/text":
		return w.countText(body)
	case "/close":
		v.window = nil
	case "/ping":
		if !uiObject(body, nil) {
			return uiError(400, "查看请求无效")
		}
	}
	return VMUIReply{Status: 204}
}

func viewerScreen(ui *VMUI, body []byte) VMUIReply {
	var q viewerDisplay
	if !uiObject(body, map[string]any{"geometry": &q.Geometry, "dpi": &q.DPI}) {
		return uiError(400, "画面参数无效")
	}
	if q != (viewerDisplay{}) {
		patch := VMResourcePatch{DesktopGeometry: &q.Geometry, DesktopDPI: &q.DPI}
		if ui.Power.Save(patch, ui.Activity) != nil {
			return uiError(400, "请选择预设的画面和缩放")
		}
	}
	s := ui.Power.View(ui.Activity)
	return uiJSON(viewerDisplay{s.DesktopGeometry, s.DesktopDPI})
}

func (v *Viewer) ticket(now time.Time, ui *VMUI, m *Maintenance, body []byte) VMUIReply {
	var tab viewerTab
	d := &tab.display
	if !uiObject(body, map[string]any{"kind": &tab.kind, "size": &tab.size, "geometry": &d.Geometry, "dpi": &d.DPI}) {
		return uiError(400, "会话参数无效")
	}
	valid := false
	switch tab.kind {
	case "desk":
		patch := VMResourcePatch{DesktopGeometry: &d.Geometry, DesktopDPI: &d.DPI}
		_, err := (VMResourcePatch{}).ApplyPatch(patch, VMConfigView{})
		valid = err == nil
	case "dev", "root":
		valid = tab.size == "100x30" || tab.size == "120x36" || tab.size == "160x48"
	}
	if !valid {
		return uiError(400, "请选择预设的会话和尺寸")
	}
	if len(v.window.tabs) >= 8 {
		return uiError(409, "最多同时打开 8 个会话")
	}
	if tab.kind == "root" && v.RootUnavailable {
		return uiError(409, "当前虚拟机没有启用 root 终端需要的内核保护。请更新系统盘并重启虚拟机")
	}
	if tab.kind == "desk" {
		if ui.Power.View(ui.Activity).RunningMemoryMB < DesktopMinMB {
			return uiError(409, "桌面需要至少 3072 MB 虚拟机内存，请调整后重启")
		}
		if m == nil || !m.desktopReady {
			return uiError(409, "虚拟机未连接桌面层，请在算力站设置中安装桌面")
		}
		if m.desktopSeq == ui.Power.bootSeq {
			return uiError(409, "虚拟机没有挂上桌面。请保存工作，在算力站设置页的「Linux 虚拟机」重启虚拟机")
		}
		for _, old := range v.window.tabs {
			if old.kind == "desk" && old.display != tab.display {
				return uiError(409, "请先关闭已有桌面标签，再用新画面设置打开桌面")
			}
		}
	}
	key := rand.Text()
	tab.expires = now.Add(30 * time.Second)
	v.window.tabs[key] = tab
	return uiJSON(map[string]string{"ticket": key})
}

// Frame injects an observed frame state transition. No bytes are exchanged.
// A second connection cannot consume a ticket already taken by the first.
func (v *Viewer) Frame(now time.Time, ui *VMUI, m *Maintenance, ticket, state string) bool {
	v.Sync(now, ui, m)
	w := v.window
	if w == nil {
		return false
	}
	tab, ok := w.tabs[ticket]
	if !ok {
		return false
	}
	switch state {
	case "connected":
		if tab.connected {
			return false
		}
		tab.connected = true
		w.tabs[ticket] = tab
	case "closed":
		delete(w.tabs, ticket)
	default:
		return false
	}
	w.last = now
	ui.Power.Touch(now)
	return true
}

// Count the characters the UI would report. Nothing is sent or retained.
func (w *viewerWindow) countText(body []byte) VMUIReply {
	var q struct {
		Ticket string `json:"ticket"`
		Text   string `json:"text"`
	}
	if len(body) > 32<<10 || DecodeStrict(body, &q) != nil || q.Text == "" {
		return uiError(400, "文字输入无效")
	}
	tab := w.tabs[q.Ticket]
	if !tab.connected || tab.kind != "desk" {
		return uiError(409, "桌面尚未连接或正在发送文字")
	}
	var result struct {
		Sent      int  `json:"sent"`
		Skipped   int  `json:"skipped"`
		Truncated bool `json:"truncated"`
	}
	for _, r := range q.Text {
		if result.Sent == 2000 {
			result.Truncated = true
			break
		}
		if unicode.IsControl(r) && r != '\t' && r != '\r' && r != '\n' {
			result.Skipped++
		} else {
			result.Sent++
		}
	}
	return uiJSON(result)
}

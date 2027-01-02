package workspace

import "strings"

// ComponentChange separates the saved selection from successful application.
// Trace names are constants. No part of a receipt is executed.
type ComponentChange struct {
	ID        string   `json:"id"`
	Component string   `json:"component"`
	On        bool     `json:"on"`
	Applied   bool     `json:"applied"`
	Written   bool     `json:"-"`
	Trace     []string `json:"-"`
}

type componentReceipt struct {
	browserUnit, browserReady, unitsChanged bool
	fail                                    string
	exit                                    int
}

func parseComponent(raw []byte) (componentReceipt, error) {
	q := componentReceipt{browserUnit: true, browserReady: true, exit: 1}
	if len(raw) == 0 {
		return q, nil
	}
	if len(raw) > 1024 {
		return q, ErrInvalid
	}
	seen, e := requestFields(raw, map[string]any{
		"browser_unit": &q.browserUnit, "browser_ready": &q.browserReady,
		"units_changed": &q.unitsChanged, "fail": &q.fail, "exit_code": &q.exit,
	})
	if e != nil || q.exit < 1 || q.exit > 255 || q.fail == "" && (seen["fail"] || seen["exit_code"]) {
		return q, ErrInvalid
	}
	return q, nil
}

type componentStage struct {
	key, label string
}

func componentPlan(name string, on, running, rdp bool, q componentReceipt) []componentStage {
	if name == "wxbridge" {
		return []componentStage{{"sync-control", "微信桥开关"}}
	}
	if on && !running {
		return nil
	}
	var plan []componentStage
	add := func(label string, keys ...string) {
		for _, key := range keys {
			plan = append(plan, componentStage{key, label})
		}
	}
	if name == "files" {
		// Only preparation, data ownership and the last start are fatal.
		if on {
			add("文件通道", "prepare:files")
			if q.unitsChanged {
				add("", "daemon-reload")
			}
			add("文件通道", "check:data")
			add("", "enable:files,acl.timer", "start-noblock:acl", "start:acl.timer")
			add("文件通道", "start:files")
		} else {
			add("", "stop:files", "disable:files", "stop:acl.timer", "disable:acl.timer", "stop:acl")
		}
		return plan
	}
	desktop := name == "desktop"
	entry := !desktop || !on || rdp
	var units []string
	if desktop {
		units = append(units, "desktop")
	}
	if entry {
		units = append(units, "xrdp", "rdp")
		if q.browserUnit {
			units = append(units, "novnc")
		}
	}
	if !on {
		add("停止转发", "stop:novnc", "stop:rdp")
		add("停止服务", "stop:xrdp")
		if desktop {
			add("停止服务", "stop:desktop")
		}
		add("停用单元", "disable:"+strings.Join(units, ","))
		return plan
	}
	add("桌面服务", "ensure:rdp")
	if desktop {
		add("桌面服务", "start:desktop")
	}
	if entry {
		add("桌面服务", "start:xrdp", "check:port")
		add("桌面转发", "start:rdp", "check:rdp")
		if q.browserReady {
			add("桌面转发", "start:novnc", "check:novnc")
		}
	}
	add("启用单元", "enable:"+strings.Join(units, ","))
	return plan
}

// Retain completed observations even if a later step fails. A start by
// itself doesn't establish a successful listener/forwarding check.
func (u *unit) componentObserved(key string) {
	d := u.lifecycle
	switch key {
	case "stop:novnc":
		d.Browser = false
	case "stop:rdp", "start:rdp":
		d.RDPForward = false
	case "stop:xrdp":
		d.RDP, d.RDPPort = false, false
	case "stop:desktop":
		d.Desktop = false
	case "start:desktop":
		d.Desktop = true
	case "start:xrdp":
		d.RDP, d.RDPPort = true, false
	case "check:port":
		d.RDPPort = true
	case "check:rdp":
		d.RDPForward = true
	case "start:novnc":
		d.Browser = false
	case "check:novnc":
		d.Browser = true
	}
}

func (m *Manager) SetComponent(id, name string, on bool) error {
	_, err := m.ApplyComponent(id, name, on, nil)
	return err
}

// ApplyComponent holds one lock across validation, the selection write and
// the observed service transitions. Bad fixtures are never persisted.
func (m *Manager) ApplyComponent(id, name string, on bool, raw []byte) (ComponentChange, error) {
	v := ComponentChange{ID: id, Component: name, On: on, Trace: []string{}}
	q, e := parseComponent(raw)
	if e != nil || name != "desktop" && name != "rdp" && name != "files" && name != "wxbridge" {
		return v, ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	switch {
	case u == nil:
		return v, &SetupError{7, "状态", "编号不存在"}
	case u.State != "running" && u.State != "stopped" && u.State != "failed":
		return v, &SetupError{3, "状态", "这一套正在创建、启动、停止或拆除，等它做完再试"}
	case name == "wxbridge" && u.Role != Comm:
		return v, &SetupError{3, "组件", "只有通讯区有微信桥"}
	case (name == "desktop" || name == "rdp") && u.setup.version < 1:
		return v, &SetupError{3, "组件", "这一套还没有安装桌面环境"}
	case name == "rdp" && on && !u.Components["desktop"]:
		return v, &SetupError{3, "组件", "桌面关着，先打开桌面"}
	}
	plan := componentPlan(name, on, u.State == "running", u.Components["rdp"], q)
	if q.fail != "" {
		found := false
		for _, s := range plan {
			if s.key == q.fail {
				found = true
				break
			}
		}
		if !found {
			return v, ErrInvalid
		}
	}
	if len(plan) > 0 && (name == "desktop" || name == "rdp") {
		d := u.liveDetail()
		d.BrowserDeployed = q.browserUnit
		u.lifecycle = &d
	}
	u.Components[name] = on
	if name == "files" && len(plan) > 0 {
		// A fresh attempt replaces the startup observation. Component
		// failures are tracked by the existing pending-selection path.
		u.fileService = nil
	}
	v.Written = true
	v.Trace = append(v.Trace, "save")
	for _, s := range plan {
		v.Trace = append(v.Trace, s.key)
		missingOK := !on && name != "wxbridge" && q.exit == 5
		if s.key == q.fail && s.label != "" && !missingOK {
			if u.pendingComponents == nil {
				u.pendingComponents = make(map[string]bool)
			}
			u.pendingComponents[name] = true
			msg := "这一步失败"
			if name == "files" {
				msg = "文件通道没有起来"
			}
			return v, &SetupError{6, s.label, msg}
		}
		if name == "desktop" || name == "rdp" {
			u.componentObserved(s.key)
		}
	}
	delete(u.pendingComponents, name)
	if name == "desktop" && len(plan) > 0 && (!on || u.Components["rdp"]) {
		delete(u.pendingComponents, "rdp")
	}
	v.Applied = len(plan) > 0
	return v, nil
}

func (u *unit) bridgeEnabled() bool {
	return u.Components["wxbridge"] && u.Components["desktop"] && !u.pendingComponents["wxbridge"] && !u.pendingComponents["desktop"]
}

func (m *Manager) BridgeEnabled(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	return u != nil && u.bridgeEnabled()
}

// CompleteBridgeControl records a successful sync of the communication
// workspace's control directory. Both a switch change and a roster save
// write the saved wxbridge policy, even when the roster text is identical.
// Storing a proposed list (or rolling it back) alone is not a successful sync.
func (m *Manager) CompleteBridgeControl(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil || u.Role != Comm || u.retired() || !u.pendingComponents["wxbridge"] {
		return false
	}
	delete(u.pendingComponents, "wxbridge")
	return true
}

// A plain installation tree has no receipt log. Only a full backup can
// preserve a still unresolved difference between policy and service state.
func (m *Manager) HasPendingComponents() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, u := range m.records {
		if len(u.pendingComponents) > 0 {
			return true
		}
	}
	return false
}

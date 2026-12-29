package workspace

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type stateFields map[string]json.RawMessage

// Exact names and explicit null handling are important for booleans:
// an unrecognized spelling must never enable an omitted component.
func stateObject(raw []byte) stateFields {
	if !utf8.Valid(raw) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, e := d.Token(); e != nil || tok != json.Delim('{') {
		return nil
	}
	fields := stateFields{}
	for d.More() {
		tok, e := d.Token()
		k, ok := tok.(string)
		if e != nil || !ok || len(fields) >= 48 || fields[k] != nil {
			return nil
		}
		var data json.RawMessage
		if d.Decode(&data) != nil {
			return nil
		}
		fields[k] = data
	}
	if tok, e := d.Token(); e != nil || tok != json.Delim('}') {
		return nil
	}
	if _, e := d.Token(); e != io.EOF {
		return nil
	}
	return fields
}
func (f stateFields) present(key string) bool { return f[key] != nil && string(f[key]) != "null" }
func (f stateFields) read(key string, dst any) bool {
	return f.present(key) && json.Unmarshal(f[key], dst) == nil
}
func (f stateFields) optional(key string, dst any) bool { return f[key] == nil || f.read(key, dst) }
func (f stateFields) allowed(keys []string) bool {
	if f == nil {
		return false
	}
	for key := range f {
		if !slices.Contains(keys, key) {
			return false
		}
	}
	return true
}

var nativeKeys = strings.Fields("id user home netns cidr hostIp nsIp hostVeth port units state failedStep homeKept createdAt updatedAt cpus memoryMB setupVersion setupMissing egressType egressHost egressPort egressAuth egressMode egressPick egressPending identity components role target contact contacts groups link xfer openPorts openPortNames")

var nativeFailureSteps = []string{
	"用户", "无 sudo 检查", "生成脚本", "单元文件冲突", "生成单元", "重载 systemd", "渲染", "网络", "网络隔离",
	"工作区服务", "环境变量", "端口", "转发", "启用单元", "停止转发", "停止服务", "停止网络", "停用单元",
	"删除网络", "删除单元文件", "删除用户", "读取链接", "清点资源", "整机软件包", "环境安装", "桌面服务",
	"桌面转发", "代理出口", "环境特征", "内部错误", "对账", "状态文件校验",
}

func nativeTimestamp(s string) bool {
	const layout = "2006-01-02T15:04:05Z"
	if len(s) != len(layout) {
		return false
	}
	_, e := time.Parse(layout, s)
	return e == nil
}

func loadNativeUnit(id string, raw []byte) *unit {
	if len(id) != 4 || id[:3] != "ws0" || id[3] < '1' || id[3] > '8' {
		return nil
	}
	f := stateObject(raw)
	if !f.allowed(nativeKeys) {
		return nil
	}
	u := &unit{Record: Record{ID: id, User: id, Role: Work, CPUs: 2, MemoryMB: 3072,
		CIDR: fmt.Sprintf("10.200.%d.0/24", id[3]-'1')}}
	if !f.read("state", &u.State) || !LegalTransition(u.State, u.State) ||
		!f.read("port", &u.Port) || portIndex(u.Port) < 0 ||
		!f.read("createdAt", &u.native.created) || !nativeTimestamp(u.native.created) ||
		!f.read("updatedAt", &u.native.updated) || !nativeTimestamp(u.native.updated) ||
		!f.optional("user", &u.User) || u.User != id && !validUser(u.User) ||
		!f.optional("role", &u.Role) || !f.optional("homeKept", &u.HomeKept) ||
		!f.optional("cpus", &u.CPUs) || u.CPUs < 1 || u.CPUs > 1024 ||
		!f.optional("memoryMB", &u.MemoryMB) || u.MemoryMB < 1 || u.MemoryMB > 16<<20 ||
		!f.optional("setupVersion", &u.setup.version) || u.setup.version < 0 || u.setup.version > 1000 ||
		!f.optional("egressPending", &u.EgressPending) {
		return nil
	}
	// A separate egress runtime owns configured exits. Never silently drop it.
	for _, key := range []string{"egressType", "egressHost", "egressPort", "egressMode", "egressPick"} {
		if f.present(key) {
			return nil
		}
	}
	var auth bool
	if f.present("egressAuth") && (!f.read("egressAuth", &auth) || auth) {
		return nil
	}
	if !u.loadNativeComponents(f) || !u.loadNativeRole(f) || !u.loadNativePorts(f) {
		return nil
	}
	var missing []string
	if !f.optional("setupMissing", &missing) {
		return nil
	}
	for _, name := range []string{"codex", "claude", "grok", "deepseek", "antigravity"} {
		if slices.Contains(missing, name) {
			u.setup.missing = append(u.setup.missing, name)
		}
	}
	if len(u.setup.missing) != len(missing) {
		return nil
	}
	// Retain the minimal provisioning prerequisite used by Setup. Restoring
	// a record does not simulate additional start, setup or pairing calls.
	switch u.State {
	case "running":
		u.history = []string{"provisioning", "stopped", "starting", "running"}
	case "stopped":
		u.history = []string{"provisioning", "stopped"}
	default:
		if u.setup.version > 0 {
			u.history = []string{"provisioning", "stopped"}
		}
		u.history = append(u.history, u.State)
	}
	u.serviceLive = u.State == "running"
	if f.present("failedStep") {
		if !f.read("failedStep", &u.setup.failedStep) || !slices.Contains(nativeFailureSteps, u.setup.failedStep) {
			return nil
		}
		u.setup.failureIndex = len(u.history)
	}
	return u
}

func (u *unit) loadNativeComponents(f stateFields) bool {
	c := map[string]bool{"desktop": true, "rdp": true, "files": true, "wxbridge": true}
	if f.present("components") {
		fields := stateObject(f["components"])
		for k := range fields {
			if _, known := c[k]; !known {
				return false
			}
		}
		for k := range c {
			if k == "wxbridge" && fields[k] == nil {
				continue
			}
			var on bool
			if !fields.read(k, &on) {
				return false
			}
			c[k] = on
		}
	}
	if u.Role == Work {
		u.native.workBridgeDisabled = !c["wxbridge"]
		delete(c, "wxbridge")
	}
	u.Components = c
	if f.present("identity") {
		var v LocaleSummary
		keys, e := requestFields(f["identity"], map[string]any{"timezone": &v.Timezone, "locale": &v.Locale, "screen": &v.Screen, "machineIdSet": &u.native.machineFlag})
		if e != nil || len(keys) != 4 || len(v.Timezone) > 64 || !validZone(v.Timezone) || !languagePattern.MatchString(v.Locale) || !validScreen(v.Screen) {
			return false
		}
		v.Configured = true
		u.locale = localeState{current: v, environment: localeEnvironment(v)}
	}
	return true
}

func (u *unit) loadNativeRole(f stateFields) bool {
	if u.Role == Work {
		for _, k := range []string{"target", "contact", "contacts", "groups", "link", "xfer"} {
			if f.present(k) {
				return false
			}
		}
		return true
	}
	if u.Role != Comm || !f.read("target", &u.Target) || u.Target == u.ID || !f.read("contact", &u.Contact) || !validName(u.Contact) {
		return false
	}
	u.Link, u.Xfer = &Link{}, &Xfer{}
	if f.present("link") {
		fields, e := requestFields(f["link"], map[string]any{"enabled": &u.Link.Enabled, "paired": &u.Link.Paired})
		if e != nil || len(fields) != 2 || u.Link.Paired && !u.Link.Enabled {
			return false
		}
	}
	if f.present("xfer") {
		fields, e := requestFields(f["xfer"], map[string]any{"enabled": &u.Xfer.Enabled, "keyed": &u.Xfer.Keyed})
		if e != nil || len(fields) != 2 || u.Xfer.Keyed && !u.Xfer.Enabled {
			return false
		}
	}
	if !f.present("contacts") {
		u.Contacts = []Contact{{Name: u.Contact, Agent: "claude"}}
	}
	for _, key := range []string{"contacts", "groups"} {
		if !f.present(key) {
			continue
		}
		var items []json.RawMessage
		if !f.read(key, &items) || len(items) > 5 {
			return false
		}
		for _, raw := range items {
			entry := stateObject(raw)
			c := Contact{Agent: "claude"}
			if !entry.read("name", &c.Name) || !entry.optional("agent", &c.Agent) || c.Agent == "" ||
				entry.present("model") && !entry.read("model", &c.Model) || entry.present("effort") && !entry.read("effort", &c.Effort) {
				return false
			}
			if key == "contacts" {
				if !entry.allowed([]string{"name", "agent", "model", "effort"}) {
					return false
				}
				u.Contacts = append(u.Contacts, c)
			} else {
				g := Group{Name: c.Name, Agent: c.Agent, Model: c.Model, Effort: c.Effort}
				if !entry.allowed([]string{"name", "agent", "model", "effort", "self", "members"}) || !entry.read("self", &g.Self) || !entry.read("members", &g.Members) {
					return false
				}
				u.Groups = append(u.Groups, g)
			}
		}
	}
	return validateContacts(u.Contacts, u.Groups) && u.Contacts[0].Name == u.Contact
}

func (u *unit) loadNativePorts(f stateFields) bool {
	req := &u.openPorts.request
	if !f.optional("openPorts", &req.Ports) || len(req.Ports) > maxOpenPorts {
		return false
	}
	allowed := map[string]bool{}
	for i, p := range req.Ports {
		if p < 1 || p > 65535 || i > 0 && p <= req.Ports[i-1] {
			return false
		}
		allowed[strconv.Itoa(p)] = true
	}
	req.Names = map[string]string{}
	if data := f["openPortNames"]; data != nil {
		names := stateObject(data)
		if names == nil {
			return false
		}
		for k := range names {
			var v string
			if !allowed[k] || !names.read(k, &v) || !ValidOpenPortName(v) {
				return false
			}
			req.Names[k] = v
		}
	}
	return true
}

// encoding/json replaces unpaired UTF-16 surrogates with U+FFFD. Do not let
// that lossy conversion turn two distinct contact names into the same peer.
func (u *unit) nativeNamesValid() bool {
	for _, c := range u.Contacts {
		if strings.ContainsRune(c.Name, utf8.RuneError) {
			return false
		}
	}
	for _, g := range u.Groups {
		if strings.ContainsRune(g.Name, utf8.RuneError) || strings.ContainsRune(g.Self, utf8.RuneError) {
			return false
		}
		for _, member := range g.Members {
			if strings.ContainsRune(member, utf8.RuneError) {
				return false
			}
		}
	}
	return true
}

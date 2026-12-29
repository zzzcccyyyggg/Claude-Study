package workspace

import (
	"slices"
	"strings"
)

// Operator grants are synthetic ordinals. No key bytes, comments,
// fingerprints or paths can enter these operations.
const fileGrantLimit = 5

type GrantChange struct {
	ID      string `json:"id"`
	Fixture int    `json:"fixture,omitempty"`
	Keys    int    `json:"keys"`
	Removed *int   `json:"removed,omitempty"`
}

func (m *Manager) FileGrantChange(id string, clear bool, raw []byte) (GrantChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return GrantChange{}, setupUnknown()
	}
	if u.retired() || u.State == "allocating" {
		return GrantChange{}, &SetupError{3, "状态", "当前状态不能设置文件通道"}
	}
	result := GrantChange{ID: id}
	if len(raw) != 0 {
		keys, e := requestFields(raw, map[string]any{"fixture": &result.Fixture})
		if e != nil || keys["fixture"] && (result.Fixture < 1 || result.Fixture > 99) {
			return GrantChange{}, ErrInvalid
		}
	}
	if !clear && result.Fixture == 0 {
		return GrantChange{}, ErrInvalid
	}
	before := len(u.operatorGrants)
	total := len(m.fileSummary(u, FileObservation{}).Files.Keys)
	index := slices.Index(u.operatorGrants, result.Fixture)
	if !clear && index < 0 && total >= fileGrantLimit {
		return GrantChange{}, grantLimitError()
	}
	if index >= 0 {
		u.operatorGrants = slices.Delete(u.operatorGrants, index, index+1)
	}
	if clear {
		if result.Fixture == 0 {
			u.operatorGrants = nil
		}
		n := before - len(u.operatorGrants)
		result.Removed = &n
	} else {
		u.operatorGrants = append(u.operatorGrants, result.Fixture)
	}
	result.Keys = total - before + len(u.operatorGrants)
	return result, nil
}
func grantLimitError() error {
	return &SetupError{3, "文件通道", "最多登记 5 项，请先清除不用的登记"}
}

type DesktopAccessStatus struct {
	ID        string `json:"id"`
	Available bool   `json:"available"`
	Inferred  bool   `json:"inferred"`
	Preview   bool   `json:"preview"`
}

// DesktopStatus takes only a closed set of observation names. The default
// is inferred from installation state, never from the host filesystem.
func (m *Manager) DesktopStatus(id string, raw []byte) (DesktopAccessStatus, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	if u == nil || u.State == "destroyed" {
		return DesktopAccessStatus{}, setupUnknown()
	}
	var observed string
	if len(raw) != 0 {
		_, e := requestFields(raw, map[string]any{"observed": &observed})
		if e != nil || observed == "" {
			return DesktopAccessStatus{}, ErrInvalid
		}
	}
	v := DesktopAccessStatus{ID: id, Preview: true, Inferred: observed == ""}
	if v.Inferred {
		observed = "missing"
		if u.setup.version >= 1 {
			observed = "available"
		}
	}
	if observed == "available" {
		v.Available = true
		return v, nil
	}
	msg := map[string]string{"missing": "还未安装好桌面环境", "not-ours": "文件归属异常", "unreadable": "无法读取", "format": "格式无效"}[observed]
	if msg == "" {
		return DesktopAccessStatus{}, ErrInvalid
	}
	return DesktopAccessStatus{}, &SetupError{6, "读取口令", msg}
}

// ClientPreview describes display metadata only. Even a successful result
// contains neither a launch command nor a connectable destination.
type ClientPreview struct {
	Preview  bool   `json:"preview"`
	ID       string `json:"id,omitempty"`
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
	Port     int    `json:"port,omitempty"`
	Group    *int   `json:"group,omitempty"`
	Redacted bool   `json:"redacted"`
}

func (m *Manager) PreviewClient(path string) (ClientPreview, error) {
	empty := ClientPreview{}
	out := ClientPreview{Preview: true, Redacted: true}
	base, query, hasQuery := strings.Cut(path, "?")
	if base == "/api/client-script" {
		out.Kind = "ps1"
		if hasQuery {
			var ok bool
			if out.Kind, ok = strings.CutPrefix(query, "kind="); !ok {
				return empty, ErrInvalid
			}
		}
		switch out.Kind {
		case "ps1", "cmd", "pl", "command":
			group := m.PortGroup()
			out.Group = &group
			out.Name = "ws-connect." + out.Kind
			return out, nil
		default:
			return empty, ErrInvalid
		}
	}
	if path == "/api/server-address" {
		out.Kind = "server"
		return out, nil
	}
	rest, ok := strings.CutPrefix(path, "/api/workspaces/")
	if !ok {
		return empty, ErrNotFound
	}
	id, kind, _ := strings.Cut(rest, "/")
	if kind != "tunnel" && kind != "rdp-tunnel" && kind != "novnc-tunnel" {
		return empty, ErrNotFound
	}
	if !commandID(id) {
		return empty, ErrInvalid
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	u := m.records[id]
	if u == nil {
		return empty, ErrNotFound
	}
	if kind != "tunnel" && u.setup.version < 1 {
		return empty, ErrState
	}
	out.ID, out.Kind, out.Port = id, kind, u.Port
	switch kind {
	case "rdp-tunnel":
		out.Port = 33890 + int(id[3]-'1')
	case "novnc-tunnel":
		out.Port = 35890 + int(id[3]-'1')
	}
	return out, nil
}

package station

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// VMAsset is a test release member. Its expected size and digest are supplied
// by the fixture owner, separately from the candidate bytes, never by a UI POST.
type VMAsset struct {
	Name   string
	Size   int64
	SHA256 string
	Data   []byte
}

// VMWorkDisk stores labels only. SystemChanges represents modifications to the
// OS layer. Packages is the list of registered packages, not installed bytes.
type VMWorkDisk struct {
	ID                                                           string
	Projects, Tools, Packages, DesktopData, Cache, SystemChanges []string
}

type Maintenance struct {
	Installed, Repair, Channel, Desktop       []VMAsset
	Disk                                      VMWorkDisk
	ImageVersion, DesktopVersion, QEMUVersion string
	Verifying                                 bool
	displayedID, token                        string
	displayedSize                             int64
	owner                                     *Power
	desktopReady                              bool
	desktopSeq                                uint64
}

type assetCheck struct {
	OK          bool   `json:"ok"`
	RepairReady bool   `json:"repair_ready,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

func checkedAssets(files, expected []VMAsset) bool {
	if len(files) == 0 || len(files) != len(expected) {
		return false
	}
	pins := make(map[string]VMAsset, len(files))
	for _, v := range expected {
		if _, found := pins[v.Name]; found || v.Name == "" || v.Size <= 0 {
			return false
		}
		pins[v.Name] = v
	}
	for _, f := range files {
		p, ok := pins[f.Name]
		if !ok || int64(len(f.Data)) != p.Size {
			return false
		}
		sum := sha256.Sum256(f.Data)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), p.SHA256) {
			return false
		}
		delete(pins, f.Name)
	}
	return true
}

func (m *Maintenance) verify(ui *VMUI, body []byte) VMUIReply {
	var local bool
	if !uiObject(body, map[string]any{"local_only": &local}) {
		return uiError(400, "核对请求无效")
	}
	if m.Verifying {
		return uiError(409, "系统文件正在核对")
	}
	if checkedAssets(m.Installed, m.Installed) {
		return uiJSON(assetCheck{OK: true})
	}
	// A successful repair check only stages installation. The fixture cannot
	// elevate privileges or replace an installed release.
	expected := m.Installed
	if len(expected) == 0 {
		expected = m.Repair
	}
	if !checkedAssets(m.Repair, expected) && !local {
		s, _, _ := ui.status()
		if !s.Online || len(m.Channel) == 0 {
			return uiError(409, "下载通道未连接。请接通后重试，或点「用本机文件」选择对应版本的原始 ZIP。")
		}
		if len(expected) == 0 {
			expected = m.Channel
		}
		if !checkedAssets(m.Channel, expected) {
			return uiError(409, "从隔离区下载或校验失败，请检查连接和磁盘空间后重试")
		}
		m.Repair = slices.Clone(m.Channel)
	}
	if !checkedAssets(m.Repair, expected) {
		return uiError(409, "系统文件尚未就绪")
	}
	return uiJSON(assetCheck{RepairReady: true, Detail: "系统文件已核对。安装时将暂停算力站，并需要 Windows 管理员确认。"})
}
func (m *Maintenance) sameDisk(ui *VMUI) bool {
	h := ui.Power.profile.Host
	return m.owner == ui.Power && h.HasDisk && m.token != "" && m.displayedID == m.Disk.ID && m.displayedSize == h.DiskBytes
}

// Both the home page and the VM configuration use desktopLayerStatus.
// A home refresh must never issue or renew a work-disk confirmation.
func (m *Maintenance) desktopLayerStatus(ui *VMUI) string {
	switch {
	case ui.DesktopBusy:
		return "preparing"
	case !m.desktopReady:
		return "missing"
	case ui.Power.State() == "running" && ui.Power.bootSeq != m.desktopSeq:
		return "attached"
	default:
		return "ready"
	}
}

func (m *Maintenance) View(ui *VMUI) VMConfigView {
	p := ui.Power
	v := p.View(ui.Activity)
	if !m.sameDisk(ui) {
		m.token = ""
		if v.HasDisk {
			m.token = rand.Text()
			m.owner = p
			m.displayedID = m.Disk.ID
			m.displayedSize = v.UsedBytes
		}
	}
	v.CanClear = v.CanClear && !ui.Activity.busy() && !ui.DesktopBusy && p.manual == nil
	v.DiskToken = m.token
	v.ImageVersion = m.ImageVersion
	v.QEMUVersion = m.QEMUVersion
	v.DesktopVersion = m.DesktopVersion
	v.DesktopState = m.desktopLayerStatus(ui)
	return v
}

func (m *Maintenance) prepare(ui *VMUI, body []byte) VMUIReply {
	if !uiObject(body, map[string]any{}) {
		return uiError(400, "准备请求无效")
	}
	if ui.DesktopBusy || ui.Power.manual != nil {
		return uiError(409, "桌面正在安装，请等下载和核对完成后再试")
	}
	if !m.desktopReady {
		if !checkedAssets(m.Desktop, m.Desktop) {
			return uiError(409, "桌面下载或校验没有成功。检查网络和磁盘空间后再点一次，会接着上次下载")
		}
		// Installing a layer during a booted session takes effect only
		// after the next successful boot, regardless of who initiated it.
		m.desktopSeq = ui.Power.bootSeq
		m.desktopReady = true
	}
	return uiJSON(m.View(ui))
}

func (m *Maintenance) diskAction(now time.Time, ui *VMUI, reset bool, body []byte) VMUIReply {
	return m.diskActionContext(context.Background(), now, ui, reset, body)
}

func (m *Maintenance) diskActionContext(ctx context.Context, now time.Time, ui *VMUI, reset bool, body []byte) VMUIReply {
	var confirm bool
	var token string
	if !uiObject(body, map[string]any{"confirm": &confirm, "disk_token": &token}) || !confirm {
		return uiError(400, "请先确认这个操作")
	}
	if token == "" {
		return uiError(400, "请重新打开工作盘配置并确认清空")
	}
	if !m.sameDisk(ui) || token != m.token {
		if reset {
			return uiError(409, "工作盘已变更，请重新打开配置并确认重置")
		}
		return uiError(409, "工作盘已变更，请重新打开配置并确认")
	}
	if !m.View(ui).CanClear {
		return uiError(409, "请先关闭虚拟机，再清空工作盘")
	}
	p := ui.Power
	if reset {
		s, cfg, _ := ui.status()
		if !s.Online {
			return uiError(409, "请连接当前配对的隔离区")
		}
		access := ManualAccess{Online: s.Online, Disconnected: cfg.Disconnected, NativeEffective: slices.Contains(s.Effective, "native")}
		plan := *p
		if _, err := plan.ManualContext(ctx, now, "start", true, access, ui.Activity); err != nil {
			return uiError(409, err.Error())
		}
		*p = plan
		m.Disk.SystemChanges = nil
	} else {
		h := &p.profile.Host
		h.HasDisk = false
		h.FreeBytes += max(0, h.DiskBytes)
		h.DiskBytes = 0
		m.Disk = VMWorkDisk{}
	}
	m.token = ""
	return uiJSON(m.View(ui))
}

// Handle is an optional, serialized in-memory wrapper around VMUI.Handle.
// No files, machine services or network endpoints are touched.
func (m *Maintenance) Handle(now time.Time, ui *VMUI, method, path string, body []byte) VMUIReply {
	return m.HandleContext(context.Background(), now, ui, method, path, body)
}

// HandleContext carries cancellation into VM lifecycle actions while keeping
// Handle as the deterministic offline wrapper used by existing callers.
func (m *Maintenance) HandleContext(ctx context.Context, now time.Time, ui *VMUI, method, path string, body []byte) VMUIReply {
	switch path {
	case "/api/vm/verify", "/api/vm/clear", "/api/vm/reset-system", "/api/vm/prepare-desktop":
		if method != "POST" {
			r := uiError(405, "请求方式不正确")
			r.Header["Allow"] = "POST"
			return r
		}
		switch path {
		case "/api/vm/verify":
			return m.verify(ui, body)
		case "/api/vm/prepare-desktop":
			return m.prepare(ui, body)
		default:
			return m.diskActionContext(ctx, now, ui, path == "/api/vm/reset-system", body)
		}
	default:
		r := ui.HandleContext(ctx, now, method, path, body)
		if r.Status != 200 {
			return r
		}
		switch path {
		case "/api/vm/config", "/api/vm/restart":
			return uiJSON(m.View(ui))
		case "/api/state", "/api/settings", "/api/connection", "/api/vm/start", "/api/vm/stop":
			// Add only the observed field. The fixture has no archive byte
			// count, download progress or live channel observation.
			var fields map[string]json.RawMessage
			if json.Unmarshal(r.Body, &fields) == nil && fields["status"] != nil && fields["settings"] != nil {
				fields["vm_desktop"], _ = json.Marshal(m.desktopLayerStatus(ui))
				return uiJSON(fields)
			}
		}
		return r
	}
}

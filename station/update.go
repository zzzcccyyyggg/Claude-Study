package station

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The station's update.Newer accepts exactly three canonical decimal
// components, each no larger than six digits. Neither input may be malformed.
var updateVersion = regexp.MustCompile("^(0|[1-9][0-9]{0,5})\\.(0|[1-9][0-9]{0,5})\\.(0|[1-9][0-9]{0,5})$")

func newerUpdate(candidate, current string) bool {
	if !updateVersion.MatchString(candidate) || !updateVersion.MatchString(current) {
		return false
	}
	a, b := strings.Split(candidate, "."), strings.Split(current, ".")
	for i := range a {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// updateSample is an in-memory test record. The signature domain and marker
// are private to this fixture. No production header or package can be loaded.
type updateSample struct {
	platform, version string
	size              int64
	digest            [sha256.Size]byte
	signature         []byte
}

func (s updateSample) marker() string {
	return "offline station sample / " + s.platform + " / " + s.version
}
func (s updateSample) record() []byte {
	return []byte(fmt.Sprintf("offline-panel-v1\n%s\n%s\n%d\n%x", s.platform, s.version, s.size, s.digest))
}
func (s updateSample) valid(pub ed25519.PublicKey, platform string) bool {
	return len(pub) == ed25519.PublicKeySize && s.platform == platform && updateVersion.MatchString(s.version) &&
		s.size > 0 && s.size <= 64<<20 && ed25519.Verify(pub, s.record(), s.signature)
}
func (s updateSample) complete() bool {
	marker := s.marker()
	return int64(len(marker)) == s.size && sha256.Sum256([]byte(marker)) == s.digest
}

// UpdatePanel is serialized by its owner, like VMUI. Service and the Mac
// handoff stand in for two independent capabilities in the Windows sample.
// No method requests a network connection, touches disk or starts a process.
type UpdatePanel struct {
	Platform          string
	Service           bool
	VMDownloading     bool
	CheckUnavailable  bool
	SubmitUnavailable bool
	current           string
	trust             ed25519.PublicKey
	samples           map[string]updateSample
	observed          string
	pending           updateSample
	rejected          [sha256.Size]byte
	submitted         string
}

// NewUpdatePanel uses an ephemeral signing key for inert, owner-selected
// metadata. Empty available means the release channel has no publication.
// Only the verification key survives construction.
func NewUpdatePanel(current, available string) UpdatePanel {
	p := UpdatePanel{Platform: "windows", Service: true, current: current}
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		return p
	}
	p.trust = pub
	if available == "" || !updateVersion.MatchString(available) {
		p.CheckUnavailable = available != ""
		return p
	}
	p.samples = make(map[string]updateSample, 2)
	for _, platform := range []string{"windows", "darwin"} {
		s := updateSample{platform: platform, version: available}
		marker := s.marker()
		s.size = int64(len(marker))
		s.digest = sha256.Sum256([]byte(marker))
		s.signature = ed25519.Sign(priv, s.record())
		p.samples[platform] = s
	}
	return p
}

const (
	noUpdateKey   = "这个安装包未内置发布公钥，请向管理员获取手动升级包。"
	waitingUpdate = "等待管理员发布签名更新。"
	checkFailed   = "这次没有取到更新（没连上服务器，或更新包核对没通过），稍后再试。"
)

func (p *UpdatePanel) canUpdate() bool { return p.Service || p.Platform == "darwin" }

// The offer is remembered even when fetching a payload is disabled. A
// previously staged version is always rechecked before it can appear ready.
func (p *UpdatePanel) state(disabled bool) (message, ready, offer string) {
	if !p.canUpdate() {
		return "", "", ""
	}
	if disabled {
		if newerUpdate(p.observed, p.current) {
			return "有新版本 " + p.observed + "，自动更新已关闭。", "", p.observed
		}
		return "自动更新已关闭。", "", ""
	}
	if len(p.trust) != ed25519.PublicKeySize {
		return noUpdateKey, "", ""
	}
	s := p.pending
	if !s.valid(p.trust, p.Platform) || !newerUpdate(s.version, p.current) || !s.complete() {
		return waitingUpdate, "", ""
	}
	if s.digest == p.rejected {
		return "版本 " + s.version + " 启动未通过，已恢复原版本，等待修复。", "", ""
	}
	return "已收到签名更新 " + s.version + "，下次开机时安装。", s.version, ""
}

// Decorate adds the original optional update fields only to full UI state
// replies. Preserve the raw JSON of unrelated fields, including large sizes.
func (p *UpdatePanel) Decorate(ui *VMUI, path string, r VMUIReply) VMUIReply {
	if r.Status != 200 || ui == nil || ui.Power == nil {
		return r
	}
	switch path {
	case "/api/state", "/api/settings", "/api/connection", "/api/vm/start", "/api/vm/stop":
	default:
		return r
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(r.Body, &obj) != nil || obj["settings"] == nil || obj["status"] == nil {
		return r
	}
	set := func(key string, v any) { obj[key], _ = json.Marshal(v) }
	set("version", p.current)
	set("platform", p.Platform)
	set("can_update", p.canUpdate())
	text, ready, offer := p.state(ui.Power.limits.UpdateDisabled)
	for k, v := range map[string]string{"update_state": text, "update_ready": ready, "update_offer": offer} {
		if v == "" {
			delete(obj, k)
		} else {
			set(k, v)
		}
	}
	r.Body, _ = json.Marshal(obj)
	return r
}

func (p *UpdatePanel) check(ui *VMUI) (string, bool) {
	if len(p.trust) != ed25519.PublicKeySize {
		return noUpdateKey, false
	}
	cfg := ui.Power.limits
	if cfg.Disconnected {
		return "已断开连接：先点「重新连接」再检查更新。", false
	}
	if !ui.Status.Paired {
		return "还没有配对，查不了更新。", false
	}
	if p.CheckUnavailable || !updateVersion.MatchString(p.current) {
		return checkFailed, false
	}
	if len(p.samples) == 0 {
		p.observed = ""
		return "服务器上还没有发布更新，当前是 " + p.current + "。", true
	}
	sample := p.samples[p.Platform]
	if !sample.valid(p.trust, p.Platform) {
		return checkFailed, false
	}
	if !newerUpdate(sample.version, p.current) {
		p.observed = sample.version
		return "已是最新版本 " + p.current + "。", true
	}
	if cfg.UpdateDisabled {
		p.observed = sample.version
		return "有新版本 " + sample.version + "（现在是 " + p.current + "）。自动更新已关闭：打开右上角的「自动更新」后会下载，下次开机时安装。", true
	}
	if !sample.complete() {
		return checkFailed, false
	}
	sample.signature = append([]byte(nil), sample.signature...)
	p.observed, p.pending = sample.version, sample
	message, ready, _ := p.state(false)
	if ready == "" {
		return message, false
	}
	return "已收到签名更新 " + ready + "：可以点「现在安装」，不点的话下次开机时自动安装。", true
}

// UIHandler.func12 checks the exact version confirmed in the Mac dialog.
// Windows delegates to a separate native confirmation window. That branch
// has no HTTP handoff and returns 404 here.
func (p *UpdatePanel) install(ui *VMUI, body []byte) VMUIReply {
	if p.Platform != "darwin" {
		return uiError(404, "404 page not found")
	}
	var version string
	if !uiObject(body, map[string]any{"version": &version}) {
		return uiError(400, "设置请求无效")
	}
	cfg := ui.Power.limits
	_, ready, _ := p.state(cfg.UpdateDisabled)
	if version == "" || version != ready || cfg.Disconnected {
		return uiError(409, "可安装的版本或连接设置已变化，请重新检查更新")
	}
	v := ui.Power.View(ui.Activity)
	if len(ui.Work) != 0 || ui.Activity.busy() || v.RunningMemoryMB > 0 || v.State != "" && v.State != "off" && v.State != "error" ||
		p.VMDownloading || ui.DesktopBusy {
		return uiError(409, "请等任务和传输完成，并关闭 Linux 虚拟机，再安装更新")
	}
	if p.SubmitUnavailable {
		return uiError(503, "未能提交安装请求，请查看算力站运行记录")
	}
	p.submitted = version
	return VMUIReply{Status: 204}
}

// RecordRollback models the owner reporting that this exact pending
// sample failed to start. It cannot change the installed version or run a
// rollback. A report for an obsolete version must not reject its successor.
func (p *UpdatePanel) RecordRollback(version string) bool {
	_, ready, _ := p.state(false)
	if version == "" || ready != version {
		return false
	}
	p.rejected = p.pending.digest
	return true
}

// SubmittedVersion records the synthetic handoff only. The current version
// and the station process are unchanged.
func (p *UpdatePanel) SubmittedVersion() string { return p.submitted }

func (p *UpdatePanel) Handle(ui *VMUI, method, path string, body []byte) VMUIReply {
	if path != "/api/update/check" && path != "/api/install-update" {
		return uiError(404, "没有这个操作")
	}
	if method != "POST" {
		r := uiError(405, "请求方式不正确")
		r.Header["Allow"] = "POST"
		return r
	}
	if ui == nil || ui.Power == nil {
		return uiError(503, "算力站没有响应")
	}
	if path == "/api/install-update" {
		return p.install(ui, body)
	}
	if !p.canUpdate() {
		return uiError(409, "只有装好的算力站服务能检查更新")
	}
	// The original check handler consumes no request fields. All candidate
	// and service information comes from the owner of this fixture.
	message, ok := p.check(ui)
	return uiJSON(map[string]any{"message": message, "ok": ok})
}

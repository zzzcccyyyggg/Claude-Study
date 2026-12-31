package station

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The preview and receipt are public UI fields. The replay accepts only
// synthetic metadata. It never needs endpoints or real credentials.
type PackageInfo struct {
	PairID  string    `json:"pairId"`
	Zone    string    `json:"zone"`
	Label   string    `json:"label,omitempty"`
	Expires time.Time `json:"expires"`
	Forever bool      `json:"forever,omitempty"`
}
type PairResult struct {
	PairID  string    `json:"pairId,omitempty"`
	OK      bool      `json:"ok"`
	Pending bool      `json:"pending,omitempty"`
	Code    string    `json:"code,omitempty"`
	Msg     string    `json:"msg"`
	User    string    `json:"user,omitempty"`
	At      time.Time `json:"at"`
}
type PairPanel struct {
	Mac          bool
	staged       PackageInfo
	active       PackageInfo
	receipt      *PairResult
	revision     uint64
	registration *registrationAttempt
}

const pairLimit = 16 << 10

var pairSampleID = regexp.MustCompile("^qa-[a-z0-9-]{1,48}$")
var pairSampleZone = regexp.MustCompile("^[a-zA-Z0-9_-]{1,32}$")
var invalidPackage = errors.New("配对文件无效，请重新选择管理员生成的「配对.lcs」。")

// Read one .lcs member without extracting any entries to disk.
func pairMember(blob []byte, mac bool) ([]byte, error) {
	if len(blob) == 0 || len(blob) > 64<<20 {
		return nil, invalidPackage
	}
	if !bytes.HasPrefix(blob, []byte("PK\x03\x04")) {
		if len(blob) > pairLimit {
			return nil, invalidPackage
		}
		return blob, nil
	}
	if mac {
		return nil, invalidPackage
	}
	z, e := zip.NewReader(bytes.NewReader(blob), int64(len(blob)))
	if e != nil {
		return nil, invalidPackage
	}
	var chosen *zip.File
	for _, f := range z.File {
		name := path.Base(f.Name)
		if !strings.EqualFold(path.Ext(name), ".lcs") || strings.HasPrefix(name, ".") {
			continue
		}
		if chosen != nil || !f.Mode().IsRegular() || !fs.ValidPath(f.Name) || strings.Contains(f.Name, "\\") || f.UncompressedSize64 > pairLimit {
			return nil, invalidPackage
		}
		chosen = f
	}
	if chosen == nil {
		return nil, invalidPackage
	}
	r, e := chosen.Open()
	if e != nil {
		return nil, invalidPackage
	}
	data, e := io.ReadAll(io.LimitReader(r, pairLimit+1))
	ce := r.Close()
	if e != nil || ce != nil || len(data) > pairLimit || uint64(len(data)) != chosen.UncompressedSize64 {
		return nil, invalidPackage
	}
	return data, nil
}

func (p *PairPanel) Handle(now time.Time, ui *VMUI, method, target, contentType string, blob []byte) VMUIReply {
	route, query, _ := strings.Cut(target, "?")
	if route != "/api/pair" {
		return uiError(404, "没有这个操作")
	}
	if method != "POST" {
		r := uiError(405, "请求方式不正确")
		r.Header["Allow"] = "POST"
		return r
	}
	if kind, _, e := mime.ParseMediaType(contentType); e != nil || kind != "application/octet-stream" {
		return uiError(415, "要 application/octet-stream")
	}
	values, e := url.ParseQuery(query)
	name := values.Get("name")
	if e != nil || len(values["name"]) != 1 || !ValidSharedName(name) || len(values["apply"]) > 1 || len(values) > 1 && !values.Has("apply") || len(values) > 2 || p.Mac && !strings.EqualFold(path.Ext(name), ".lcs") {
		return uiError(400, invalidPackage.Error())
	}
	data, e := pairMember(blob, p.Mac)
	if e != nil {
		return uiError(400, e.Error())
	}
	var profile PackageInfo
	var sample string
	fields := map[string]any{"fixture": &sample, "pairId": &profile.PairID, "zone": &profile.Zone, "label": &profile.Label, "expires": &profile.Expires}
	if !uiObject(data, fields) || sample != "offline-v1" || !pairSampleID.MatchString(profile.PairID) || !pairSampleZone.MatchString(profile.Zone) || profile.Expires.IsZero() {
		return uiError(400, invalidPackage.Error())
	}
	if !now.Before(profile.Expires) {
		return uiError(400, "配对文件已过期")
	}
	profile.Forever = profile.Expires.Equal(time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC))
	profile.Label = strings.TrimSpace(profile.Label)
	if utf8.RuneCountInString(profile.Label) > 40 || strings.ContainsAny(profile.Label, ".:/\\") || strings.IndexFunc(profile.Label, unicode.IsControl) >= 0 {
		profile.Label = ""
	}
	if values.Get("apply") == "1" {
		if ui == nil || ui.Power == nil {
			return uiError(503, "算力站没有响应")
		}
		if p.receipt != nil && p.receipt.Pending {
			return uiError(409, "正在连接新的隔离区")
		}
		p.staged = profile
		p.revision = ui.ConnectionEpoch()
		p.receipt = &PairResult{PairID: profile.PairID, Pending: true, At: now, Msg: "等待连接确认"}
	}
	return uiJSON(profile)
}

// Complete is an explicit fixture event. Keep the previous owner when a
// pending request fails, expires, or is overtaken by a disconnect.
func (p *PairPanel) Complete(now time.Time, ui *VMUI, id string, ok bool) VMUIReply {
	if p.registration != nil {
		return uiError(409, "请等待登记结果")
	}
	return p.finish(now, ui, id, ok, "network", "没有连上新的隔离区")
}

func (p *PairPanel) finish(now time.Time, ui *VMUI, id string, ok bool, code, message string) VMUIReply {
	if ui == nil || ui.Power == nil || p.receipt == nil || !p.receipt.Pending || p.staged.PairID != id {
		return uiError(409, "没有相符的待确认连接")
	}
	r := PairResult{PairID: id, At: now}
	switch {
	case p.revision != ui.ConnectionEpoch():
		r.Code, r.Msg = "stale", "连接已变化"
	case !now.Before(p.staged.Expires):
		r.Code, r.Msg = "expired", "配对文件已过期"
	case !ok:
		r.Code, r.Msg = code, message
	default:
		s, cfg, _ := ui.status()
		s.Online, s.Paired, s.Account, s.Since = false, true, p.staged.Zone, now
		cfg.Disconnected = false
		s.Problem = ""
		s.Allowed = []string{}
		s.Effective = []string{}
		if v := ui.commitControl(s, cfg, p.revision+1); v.Status != 200 {
			return v
		}
		p.active = p.staged
		r.OK, r.User, r.Msg = true, p.active.Zone, "配对成功"
	}
	p.staged = PackageInfo{}
	p.registration = nil
	p.receipt = &r
	return uiJSON(r)
}

func (p *PairPanel) Decorate(r VMUIReply) VMUIReply {
	if r.Status != 200 {
		return r
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(r.Body, &fields) != nil || fields["settings"] == nil || fields["status"] == nil {
		return r
	}
	fields["can_switch"] = json.RawMessage("true")
	if p.receipt != nil {
		fields["pair"], _ = json.Marshal(p.receipt)
	}
	if p.active.Label != "" {
		fields["label"], _ = json.Marshal(p.active.Label)
	}
	return uiJSON(fields)
}

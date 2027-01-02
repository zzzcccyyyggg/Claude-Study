package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrCommSpecMissing = errors.New("缺少通信区软件清单")
	ErrCommSpecInvalid = errors.New("通信区软件清单格式无效")
	commFileName       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,200}$`)
	commFileDigest     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	commRelease        = regexp.MustCompile(`^[0-9]+(\.[0-9]+){1,3}$`)
)

type CommPackage struct {
	File    string `json:"file"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Version string `json:"version,omitempty"`
}
type CommSpec struct {
	Wechat CommPackage   `json:"wechat"`
	Wheels []CommPackage `json:"wheels"`
}

func parseCommItem(value any, main bool) (CommPackage, bool) {
	obj, ok := value.(map[string]any)
	if !ok {
		return CommPackage{}, false
	}
	file, _ := obj["file"].(string)
	url, _ := obj["url"].(string)
	digest, _ := obj["sha256"].(string)
	if !commFileName.MatchString(file) || !commFileDigest.MatchString(digest) ||
		!strings.HasPrefix(url, "https://") || utf8.RuneCountInString(url) > 1000 ||
		strings.IndexFunc(url, func(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }) >= 0 {
		return CommPackage{}, false
	}
	item := CommPackage{File: file, URL: url, SHA256: digest}
	if main {
		item.Version, _ = obj["version"].(string)
		return item, strings.HasSuffix(file, ".deb") && commRelease.MatchString(item.Version)
	}
	return item, strings.HasSuffix(file, ".whl")
}

// ParseCommSpec validates metadata only. URLs are kept as opaque labels,
// never opened. Extra keys are ignored and all required keys are case-sensitive.
func ParseCommSpec(raw []byte) (CommSpec, error) {
	if len(raw) == 0 {
		return CommSpec{}, ErrCommSpecMissing
	}
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if !utf8.Valid(raw) || !json.Valid(raw) || dec.Decode(&obj) != nil {
		return CommSpec{}, ErrCommSpecInvalid
	}
	app, ok := parseCommItem(obj["wechat"], true)
	wheels, _ := obj["wheels"].([]any)
	if !ok || len(wheels) == 0 {
		return CommSpec{}, ErrCommSpecInvalid
	}
	spec := CommSpec{Wechat: app, Wheels: make([]CommPackage, 0, len(wheels))}
	seen := map[string]bool{app.File: true}
	for _, w := range wheels {
		wheel, valid := parseCommItem(w, false)
		if !valid || seen[wheel.File] {
			return CommSpec{}, ErrCommSpecInvalid
		}
		seen[wheel.File] = true
		spec.Wheels = append(spec.Wheels, wheel)
	}
	return spec, nil
}

type CommPackageRequest struct {
	Spec            json.RawMessage   `json:"spec"`
	Cached          []string          `json:"cached"`
	BridgeInstalled bool              `json:"bridgeInstalled"`
	Uploads         map[string][]byte `json:"uploads,omitempty"`
	Fallback        map[string][]byte `json:"fallback,omitempty"`
}

type CommPackageStep struct {
	File           string `json:"file"`
	Source         string `json:"source"`
	Status         string `json:"status"`
	UploadRejected bool   `json:"uploadRejected,omitempty"`
}

type CommPackagePlan struct {
	Ready           bool              `json:"ready"`
	Missing         []string          `json:"missing"`
	WechatVersion   *string           `json:"wechatVersion"`
	BridgeInstalled *bool             `json:"bridgeInstalled,omitempty"`
	Problem         string            `json:"problem,omitempty"`
	Steps           []CommPackageStep `json:"steps"`
	Remaining       []string          `json:"remaining"`
	CanPrepare      bool              `json:"canPrepare"`
	Failure         string            `json:"failure,omitempty"`
}

func (it CommPackage) matches(content []byte) bool {
	hash := sha256.Sum256(content)
	return hex.EncodeToString(hash[:]) == it.SHA256
}

func (it CommPackage) checkCandidate(q CommPackageRequest) CommPackageStep {
	step := CommPackageStep{File: it.File, Source: "none", Status: "missing"}
	if b, ok := q.Uploads[it.File]; ok && b != nil {
		if it.matches(b) {
			step.Source, step.Status = "upload", "verified"
			return step
		}
		step.UploadRejected = true
	}
	if b, ok := q.Fallback[it.File]; ok && b != nil {
		step.Source = "fallback"
		if it.matches(b) {
			step.Status = "verified"
		} else {
			step.Status = "hash-mismatch"
		}
	}
	return step
}

// CheckCommPackages distinguishes the current regular-file inventory
// from a dry run with caller-supplied bytes. Stop at the first unresolved
// item. Never persist bytes, fetch URLs or change the caller's inventory.
func CheckCommPackages(q CommPackageRequest) CommPackagePlan {
	p := CommPackagePlan{Missing: []string{}, Steps: []CommPackageStep{}, Remaining: []string{}}
	spec, err := ParseCommSpec(q.Spec)
	if err != nil {
		p.Problem = err.Error()
		p.Failure = "invalid-spec"
		if err == ErrCommSpecMissing {
			p.Failure = "missing-spec"
		}
		return p
	}
	p.WechatVersion = &spec.Wechat.Version
	p.BridgeInstalled = &q.BridgeInstalled
	present := commFileSet(q.Cached)
	items := spec.items()
	p.Missing = missingCommFiles(items, present)
	p.Ready = len(p.Missing) == 0 && q.BridgeInstalled
	verified := 0
	for _, item := range items {
		if present[item.File] {
			p.Steps = append(p.Steps, CommPackageStep{File: item.File, Source: "cache", Status: "present"})
			continue
		}
		step := item.checkCandidate(q)
		p.Steps = append(p.Steps, step)
		if step.Status != "verified" {
			p.Failure = step.Status
			break
		}
		verified++
	}
	p.Remaining = append(p.Remaining, p.Missing[verified:]...)
	if p.Failure == "" && !q.BridgeInstalled {
		p.Failure = "bridge-unavailable"
	}
	p.CanPrepare = p.Failure == ""
	return p
}

func (s CommSpec) items() []CommPackage {
	return append([]CommPackage{s.Wechat}, s.Wheels...)
}

func commFileSet(names []string) map[string]bool {
	present := make(map[string]bool, len(names))
	for _, name := range names {
		present[name] = true
	}
	return present
}

func missingCommFiles(items []CommPackage, present map[string]bool) []string {
	missing := []string{}
	for _, item := range items {
		if !present[item.File] {
			missing = append(missing, item.File)
		}
	}
	return missing
}

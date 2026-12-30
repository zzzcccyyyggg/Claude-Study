package wxbridge

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type ProcessSample struct {
	UID     int    `json:"uid"`
	Cmdline string `json:"cmdline"`
	Rollup  string `json:"rollup"`
}

type MemorySample struct {
	Path    string `json:"path"`
	Current string `json:"current"`
	Max     string `json:"max"`
	Stat    string `json:"stat"`
}

type MemoryFixture struct {
	UID       int               `json:"uid"`
	Processes []ProcessSample   `json:"processes"`
	Current   MemorySample      `json:"current"`
	Samples   []MemorySample    `json:"samples"`
	Raw       *RawMemoryFixture `json:"raw,omitempty"`
}

// RawMemoryFixture models separate reads. Samples are the earlier periodic
// readings. A non-nil list requests one more reading after Current.
type RawMemoryFixture struct {
	Processes []MemoryProcess     `json:"processes"`
	ListError bool                `json:"list_error,omitempty"`
	Current   MemoryObservation   `json:"current"`
	Samples   []MemoryObservation `json:"samples"`
	Final     *MemoryObservation  `json:"final,omitempty"`
}

type MemoryProcess struct {
	PID          string `json:"pid"`
	UID          int    `json:"uid"`
	Cmdline      []byte `json:"cmdline"`
	Rollup       string `json:"rollup"`
	StatError    bool   `json:"stat_error,omitempty"`
	CmdlineError bool   `json:"cmdline_error,omitempty"`
	RollupError  bool   `json:"rollup_error,omitempty"`
}

// Path is the supplied cgroup membership text. Directory keys are opaque
// labels within this observation. A missing file models a failed read.
type MemoryObservation struct {
	Path        string                     `json:"path"`
	Directories map[string]MemoryDirectory `json:"directories"`
}

type MemoryDirectory struct {
	Current string `json:"current"`
	Max     string `json:"max"`
	Stat    string `json:"stat"`
}

type MemoryReport struct {
	Groups      map[string]int64 `json:"groupsMB"`
	Cgroup      map[string]any   `json:"cgroupMB"`
	PeakCurrent *int64           `json:"peakCurrentMB"`
	PeakAnon    *int64           `json:"peakAnonMB"`
	SuggestMax  int64            `json:"suggestMaxMB"`
	Lines       []string         `json:"lines,omitempty"`
}

var memoryGroups = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"微信", regexp.MustCompile(`/\.local/opt/wechat/|^\./wechat|WeChatAppEx|/wechat($|[\x09-\x0d\x1c-\x20\x85\p{Z}])`)},
	{"OCR 和本程序", regexp.MustCompile("wxbridge")},
	{"Orca", regexp.MustCompile("orca")},
	{"Chrome", regexp.MustCompile("chrome")},
	{"桌面", regexp.MustCompile("Xvnc|xfce|xfwm|xfdesktop|xfsettings|fcitx|dbus|panel|Thunar|tumbler|at-spi|xclip|gvfs")},
}
var errSample = errors.New("无效的诊断样本")

// str.isdigit also includes non-decimal digits (e.g. superscripts).
var memoryPID = regexp.MustCompile(`^[\p{Nd}²³¹\x{1369}-\x{1371}\x{19da}⁰⁴-⁹₀-₉①-⑨⑴-⑼⒈-⒐⓪⓵-⓽⓿❶-❾➀-➈➊-➒\x{10a40}-\x{10a43}\x{10e60}-\x{10e68}\x{11052}-\x{1105a}\x{1f100}-\x{1f10a}]+$`)

func (s MemoryObservation) sample() MemorySample {
	result := MemorySample{Path: s.Path}
	path, first, ok := memoryMembership(s.Path)
	if !ok {
		return result
	}
	dir := path
	if strings.HasSuffix(first, ".slice") {
		dir = "/" + first
	}
	entry := s.Directories[dir]
	result.Current, result.Max, result.Stat = entry.Current, entry.Max, entry.Stat
	return result
}

func memoryMembership(raw string) (path, first string, ok bool) {
	_, path, ok = strings.Cut(strings.TrimFunc(raw, modelSpace), "::")
	first, _, _ = strings.Cut(strings.Trim(path, "/"), "/")
	return
}

func (f *MemoryFixture) observe() error {
	raw := f.Raw
	if f.Processes != nil || f.Current != (MemorySample{}) || f.Samples != nil ||
		raw.ListError || len(raw.Processes) > 8192 || len(raw.Samples) > 4096 ||
		raw.Final != nil && raw.Samples == nil {
		return errSample
	}
	seen := make(map[string]bool)
	for _, p := range raw.Processes {
		if !memoryPID.MatchString(p.PID) {
			continue
		}
		if seen[p.PID] {
			return errSample
		}
		seen[p.PID] = true
		if p.StatError || p.UID != f.UID || p.CmdlineError || p.RollupError {
			continue
		}
		f.Processes = append(f.Processes, ProcessSample{UID: p.UID, Cmdline: strings.ToValidUTF8(string(p.Cmdline), "�"), Rollup: p.Rollup})
	}
	f.Current = raw.Current.sample()
	if raw.Samples != nil {
		f.Samples = make([]MemorySample, len(raw.Samples))
		for i, s := range raw.Samples {
			f.Samples[i] = s.sample()
		}
	}
	return nil
}

// The original text reader accepts Python integer separators, a leading
// plus sign, and decimal digits from any script. Retain the existing
// nonnegative bounds on both counters and PSS.
func memoryUint(text string, bits int) (int64, error) {
	text = strings.TrimPrefix(strings.TrimSpace(text), "+")
	var digits strings.Builder
	allowSeparator := false
	for _, r := range text {
		if r == '_' && allowSeparator {
			allowSeparator = false
			continue
		}
		if !unicode.IsDigit(r) || digits.Len() >= 4300 {
			return 0, errSample
		}
		if r > 127 {
			start := r
			for unicode.IsDigit(start - 1) {
				start--
			}
			r = '0' + (r-start)%10
		}
		digits.WriteByte(byte(r))
		allowSeparator = true
	}
	if !allowSeparator {
		return 0, errSample
	}
	v, e := strconv.ParseUint(digits.String(), 10, bits)
	if e != nil {
		return 0, errSample
	}
	return int64(v), nil
}

func processMemory(f MemoryFixture) (map[string]int64, error) {
	sizes := map[string]int64{"其他": 0}
	for _, g := range memoryGroups {
		sizes[g.name] = 0
	}
	for _, p := range f.Processes {
		if p.UID != f.UID {
			continue
		}
		cmd := strings.TrimFunc(strings.ReplaceAll(p.Cmdline, "\x00", " "), modelSpace)
		if cmd == "" {
			continue
		}
		group := "其他"
		for _, g := range memoryGroups {
			if g.pattern.MatchString(cmd) {
				group = g.name
				break
			}
		}
		for _, l := range strings.FieldsFunc(p.Rollup, func(r rune) bool { return r == '\r' || r == '\n' }) {
			if !strings.HasPrefix(l, "Pss:") {
				continue
			}
			fields := strings.FieldsFunc(l, modelSpace)
			if len(fields) < 2 {
				return nil, errSample
			}
			kb, err := memoryUint(fields[1], 48)
			if err != nil {
				return nil, errSample
			}
			sizes[group] += kb
			break
		}
	}
	for group, kb := range sizes {
		sizes[group] = kb / 1024
	}
	return sizes, nil
}

func memoryNumbers(s MemorySample) (map[string]any, error) {
	out := map[string]any{}
	_, first, ok := memoryMembership(s.Path)
	if !ok {
		return out, nil
	}
	out["slice"] = first
	parse := func(key, raw string) error {
		n, e := memoryUint(raw, 63)
		if e != nil {
			return errSample
		}
		out[key] = int64(n >> 20)
		return nil
	}
	if cur := strings.TrimFunc(s.Current, modelSpace); cur != "" && parse("current", cur) != nil {
		return nil, errSample
	}
	if mx := strings.TrimFunc(s.Max, modelSpace); mx == "max" {
		out["max"] = nil
	} else if mx != "" && parse("max", mx) != nil {
		return nil, errSample
	}
	// str.splitlines accepts more separators than the rollup file iterator.
	for _, line := range strings.FieldsFunc(strings.TrimFunc(s.Stat, modelSpace), func(r rune) bool {
		return strings.ContainsRune("\n\r\v\f\x1c\x1d\x1e\u0085\u2028\u2029", r)
	}) {
		k, v, _ := strings.Cut(line, " ")
		if (k == "anon" || k == "file") && parse(k, v) != nil {
			return nil, errSample
		}
	}
	return out, nil
}

// SummarizeMemory only parses supplied strings. No machine process list,
// file path, or command line is consulted at run time.
func SummarizeMemory(f MemoryFixture) (MemoryReport, error) {
	if len(f.Processes) > 8192 || len(f.Samples) > 4096 || f.UID < 0 {
		return MemoryReport{}, errSample
	}
	if f.Raw != nil && f.observe() != nil {
		return MemoryReport{}, errSample
	}
	groups, err := processMemory(f)
	if err != nil {
		return MemoryReport{}, err
	}
	cg, err := memoryNumbers(f.Current)
	if err != nil {
		return MemoryReport{}, err
	}
	r := MemoryReport{Groups: groups, Cgroup: cg}
	anon, _ := cg["anon"].(int64)
	if f.Samples != nil {
		// The final read belongs to the sampler. A failed periodic sample
		// is ignored, but a malformed final reading fails the diagnostic.
		final := cg
		if f.Raw != nil && f.Raw.Final != nil {
			final, err = memoryNumbers(f.Raw.Final.sample())
			if err != nil {
				return MemoryReport{}, err
			}
		}
		peak, _ := final["anon"].(int64)
		current, _ := final["current"].(int64)
		for _, s := range f.Samples {
			m, e := memoryNumbers(s)
			if e != nil {
				continue
			}
			v, _ := m["anon"].(int64)
			w, _ := m["current"].(int64)
			peak = max(peak, v)
			current = max(current, w)
		}
		r.PeakAnon = &peak
		r.PeakCurrent = &current
		anon = max(anon, peak)
	}
	if anon == 0 {
		for _, v := range groups {
			anon += v
		}
	}
	r.SuggestMax = (anon + 400 + 255) / 256 * 256
	if f.Raw != nil {
		r.Lines = r.display()
	}
	return r, nil
}

func (r MemoryReport) display() []string {
	var parts []string
	for _, g := range memoryGroups {
		parts = append(parts, fmt.Sprintf("%s %d", g.name, r.Groups[g.name]))
	}
	parts = append(parts, fmt.Sprintf("其他 %d", r.Groups["其他"]))
	lines := []string{"按组件（MB）：" + strings.Join(parts, "，")}
	if cg := r.Cgroup; len(cg) > 0 {
		value := func(k string) string {
			if cg[k] == nil {
				return "None"
			}
			return fmt.Sprint(cg[k])
		}
		limit := "不限"
		if n, ok := cg["max"].(int64); ok && n > 0 {
			limit = strconv.FormatInt(n, 10)
		}
		lines = append(lines, fmt.Sprintf("%s 现在 %s MB（程序 %s、缓存 %s），上限 %s MB",
			value("slice"), value("current"), value("anon"), value("file"), limit))
	}
	if r.PeakCurrent != nil {
		lines = append(lines, fmt.Sprintf("这一轮里的峰值：占用 %d MB、其中程序 %d MB", *r.PeakCurrent, *r.PeakAnon))
	}
	return append(lines, fmt.Sprintf("建议内存上限 %d MB（程序峰值 + 400 MB 余量，按 256 取整）", r.SuggestMax))
}

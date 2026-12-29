package wxbridge

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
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
	UID       int             `json:"uid"`
	Processes []ProcessSample `json:"processes"`
	Current   MemorySample    `json:"current"`
	Samples   []MemorySample  `json:"samples"`
}

type MemoryReport struct {
	Groups      map[string]int64 `json:"groupsMB"`
	Cgroup      map[string]any   `json:"cgroupMB"`
	PeakCurrent *int64           `json:"peakCurrentMB"`
	PeakAnon    *int64           `json:"peakAnonMB"`
	SuggestMax  int64            `json:"suggestMaxMB"`
}

var memoryGroups = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"微信", regexp.MustCompile(`/\.local/opt/wechat/|^\./wechat|WeChatAppEx|/wechat($|\s)`)},
	{"OCR 和本程序", regexp.MustCompile("wxbridge")},
	{"Orca", regexp.MustCompile("orca")},
	{"Chrome", regexp.MustCompile("chrome")},
	{"桌面", regexp.MustCompile("Xvnc|xfce|xfwm|xfdesktop|xfsettings|fcitx|dbus|panel|Thunar|tumbler|at-spi|xclip|gvfs")},
}
var errSample = errors.New("无效的诊断样本")

func processMemory(f MemoryFixture) (map[string]int64, error) {
	sizes := map[string]int64{"其他": 0}
	for _, g := range memoryGroups {
		sizes[g.name] = 0
	}
	for _, p := range f.Processes {
		if p.UID != f.UID {
			continue
		}
		cmd := strings.TrimSpace(strings.ReplaceAll(p.Cmdline, "\x00", " "))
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
		for _, l := range strings.Split(p.Rollup, "\n") {
			if !strings.HasPrefix(l, "Pss:") {
				continue
			}
			fields := strings.Fields(l)
			if len(fields) < 2 {
				return nil, errSample
			}
			kb, err := strconv.ParseUint(fields[1], 10, 48)
			if err != nil {
				return nil, errSample
			}
			sizes[group] += int64(kb)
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
	_, path, ok := strings.Cut(strings.TrimSpace(s.Path), "::")
	if !ok {
		return out, nil
	}
	out["slice"], _, _ = strings.Cut(strings.Trim(path, "/"), "/")
	parse := func(key, raw string) error {
		n, e := strconv.ParseUint(strings.TrimSpace(raw), 10, 63)
		if e != nil {
			return errSample
		}
		out[key] = int64(n >> 20)
		return nil
	}
	if cur := strings.TrimSpace(s.Current); cur != "" && parse("current", cur) != nil {
		return nil, errSample
	}
	if mx := strings.TrimSpace(s.Max); mx == "max" {
		out["max"] = nil
	} else if mx != "" && parse("max", mx) != nil {
		return nil, errSample
	}
	for _, line := range strings.Split(strings.TrimSpace(s.Stat), "\n") {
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
		current, _ := cg["current"].(int64)
		for _, s := range f.Samples {
			m, e := memoryNumbers(s)
			if e != nil {
				continue
			}
			v, _ := m["anon"].(int64)
			w, _ := m["current"].(int64)
			anon = max(anon, v)
			current = max(current, w)
		}
		r.PeakAnon = new(int64)
		*r.PeakAnon = anon
		r.PeakCurrent = &current
	}
	if anon == 0 {
		for _, v := range groups {
			anon += v
		}
	}
	r.SuggestMax = (anon + 400 + 255) / 256 * 256
	return r, nil
}

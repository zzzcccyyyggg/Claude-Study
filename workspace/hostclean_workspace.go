package workspace

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type HostCleanWorkspace struct {
	Entries     []HostCleanEntry  `json:"entries,omitempty"`
	Journal     *HostCleanJournal `json:"journal,omitempty"`
	OffRoot     bool              `json:"offRoot,omitempty"`
	Unavailable bool              `json:"unavailable,omitempty"`
	Partial     bool              `json:"partial,omitempty"`
}

// Parent and Name are display labels. Kind determines the category. The
// directory kind is information only and cannot be selected for cleanup.
type HostCleanEntry struct {
	Kind       string `json:"kind"`
	Name       string `json:"name,omitempty"`
	Parent     string `json:"parent,omitempty"`
	Object     string `json:"object,omitempty"`
	Platform   string `json:"platform,omitempty"`
	Bytes      int64  `json:"bytes"`
	AgeSeconds int64  `json:"ageSeconds,omitempty"`
	InUse      bool   `json:"inUse,omitempty"`
	OtherOwner bool   `json:"otherOwner,omitempty"`
	Irregular  bool   `json:"irregular,omitempty"`
	Stuck      bool   `json:"stuck,omitempty"`
	OffRoot    bool   `json:"offRoot,omitempty"`
}

// Copied and Changed summarize the legacy record's disposition and the
// comparison of its device, inode, size and modification time with the copy.
type HostCleanJournal struct {
	Bytes         int64 `json:"bytes"`
	SidecarBytes  int64 `json:"sidecarBytes,omitempty"`
	OtherOwner    bool  `json:"otherOwner,omitempty"`
	Irregular     bool  `json:"irregular,omitempty"`
	InUse         bool  `json:"inUse,omitempty"`
	Domain        bool  `json:"domain,omitempty"`
	InvalidDomain bool  `json:"invalidDomain,omitempty"`
	Metadata      bool  `json:"metadata,omitempty"`
	Copied        bool  `json:"copied,omitempty"`
	Converted     bool  `json:"converted,omitempty"`
	Changed       bool  `json:"changed,omitempty"`
	Stuck         bool  `json:"stuck,omitempty"`
}

func (w *HostCleanWorkspace) valid(accept func(int64) bool) bool {
	if j := w.Journal; j != nil && (!accept(j.Bytes) || !accept(j.SidecarBytes)) {
		return false
	}
	for _, e := range w.Entries {
		if !accept(e.Bytes) || e.AgeSeconds < 0 {
			return false
		}
		for _, name := range []string{e.Name, e.Parent, e.Object, e.Platform} {
			if name != "" && !cleanLabel(name) {
				return false
			}
		}
		switch e.Kind {
		case "pip", "npm", "go-build", "go-mod":
		case "old-bin", "orca", "runtime", "tmp", "directory":
			if e.Name == "" {
				return false
			}
		default:
			return false
		}
		if e.Kind != "directory" && (e.Parent != "" || e.Object != "") {
			return false
		}
	}
	return true
}

func (j *HostCleanJournal) candidate() (int64, string) {
	if j == nil || j.OtherOwner || j.Irregular {
		return 0, ""
	}
	n := j.Bytes + j.SidecarBytes
	switch {
	case j.InUse:
		return n, "Orca 还开着这个旧库"
	case !j.Domain:
		return n, "没有 Orca 的新库，确认不了已经转过去"
	case j.InvalidDomain:
		return n, "确认不了已经转过去"
	case !j.Metadata:
		return n, "新库里没有转换记录，确认不了已经转过去"
	case !j.Copied || !j.Converted:
		return n, "新库里的记录不是「已整份转入」"
	case j.Changed:
		return n, "旧库在转换之后又变过，先不删"
	}
	return n, ""
}

var (
	oldProgram    = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,120}\.old$`)
	protectedTemp = regexp.MustCompile(`^\.(?:(?:X11|ICE|XIM|font|Test)-unix|X[0-9]{1,4}-lock)$`)
)

// Keep the newest entry independently for each platform and artifact kind.
// Newest is selected before filtering occupied versions.
func (w *HostCleanWorkspace) candidates() map[string][]int {
	selected := map[string][]int{}
	newest := map[string]int{}
	add := func(kind string, i int) { selected[kind] = append(selected[kind], i) }
	for i, v := range w.Entries {
		if v.OtherOwner || v.Irregular {
			continue
		}
		switch v.Kind {
		case "pip", "npm", "go-build", "go-mod":
			if v.Bytes > 0 {
				add("caches", i)
			}
		case "old-bin":
			if !v.InUse && oldProgram.MatchString(v.Name) {
				add("old-bins", i)
			}
		case "tmp":
			if !v.InUse && v.AgeSeconds >= oldTemporaryAge && !protectedTemp.MatchString(v.Name) {
				add("tmp", i)
			}
		case "runtime", "orca":
			if strings.HasPrefix(v.Name, ".") || v.Name == "runtimes" {
				continue
			}
			platform := v.Platform
			if platform == "" {
				platform = "linux-x64-glibc"
			}
			if platform != "linux-x64-glibc" && platform != "linux-arm64-glibc" {
				continue
			}
			key := platform + ":" + v.Kind
			previous, ok := newest[key]
			if !ok {
				newest[key] = i
				continue
			}
			prior := w.Entries[previous]
			if v.AgeSeconds < prior.AgeSeconds || v.AgeSeconds == prior.AgeSeconds && v.Name > prior.Name {
				newest[key] = i
				i = previous
			}
			if !w.Entries[i].InUse {
				add("orca-old", i)
			}
		}
	}
	return selected
}

func (w *HostCleanWorkspace) describe(s *HostCleanScan, id string) {
	selected := w.candidates()
	total := func(kind string) int64 {
		var n int64
		for _, i := range selected[kind] {
			n += w.Entries[i].Bytes
		}
		return n
	}
	s.add(id+":caches", "下载缓存（pip、npm、Go），下次用到时重新下载", total("caches"), "")
	var names []string
	for _, i := range selected["old-bins"] {
		name, _, _ := strings.Cut(w.Entries[i].Name, ".")
		names = append(names, name)
	}
	slices.Sort(names)
	s.add(id+":old-bins", "智能体自动升级留下的旧程序（"+strings.Join(names, "、")+"）", total("old-bins"), "")
	s.add(id+":orca-old", "Orca 不再用的旧版本文件", total("orca-old"), "")
	n, why := w.Journal.candidate()
	s.add(id+":orca-journal", "Orca 旧的会话库（已整份转入新库）", n, why)
	s.add(id+":tmp", fmt.Sprintf("私有 /tmp 里 3 天以上没动过的东西（%d 项）", len(selected["tmp"])), total("tmp"), "")
	if !w.OffRoot && !w.Partial {
		w.describeHome(s, id)
	}
}

func (w *HostCleanWorkspace) describeHome(s *HostCleanScan, id string) {
	const minimum = 100 * cleanMiB
	var total int64
	var rows []HostCleanBig
	grouped := map[string]map[string]int64{}
	add := func(parent, child string, n int64) {
		if grouped[parent] == nil {
			grouped[parent] = map[string]int64{}
		}
		grouped[parent][child] += n
	}
	seen := map[string]bool{}
	for _, v := range w.Entries {
		if v.OffRoot || v.Kind == "tmp" {
			continue
		}
		if v.Object != "" {
			if seen[v.Object] {
				continue
			}
			seen[v.Object] = true
		}
		total += v.Bytes
		switch v.Kind {
		case "old-bin":
			add(".local", "bin", v.Bytes)
		case "runtime", "orca":
			add(".orca", "orcad-artifacts", v.Bytes)
		case "directory":
			if v.Parent == "" {
				add(v.Name, "", v.Bytes)
				continue
			}
			switch v.Parent + "/" + v.Name {
			case ".cache/pip", ".npm/_cacache", ".cache/go-build", "go/pkg":
				continue
			}
			add(v.Parent, v.Name, v.Bytes)
		}
	}
	if j := w.Journal; j != nil {
		total += j.Bytes + j.SidecarBytes
		add(".orca", "agent-session-journal.db", j.Bytes)
		add(".orca", "", j.SidecarBytes)
	}
	for name, parts := range grouped {
		var sum int64
		hasChild := false
		for child, n := range parts {
			sum += n
			if child != "" && n >= minimum {
				rows = append(rows, HostCleanBig{id, name + "/" + child, n})
				hasChild = true
			}
		}
		if !hasChild && sum >= minimum {
			rows = append(rows, HostCleanBig{id, name, sum})
		}
	}
	slices.SortFunc(rows, func(a, b HostCleanBig) int {
		if a.Bytes == b.Bytes {
			return strings.Compare(b.Path, a.Path)
		}
		return compareCleanSize(a.Bytes, b.Bytes)
	})
	s.Big = append(s.Big, rows[:min(5, len(rows))]...)
	s.Homes = append(s.Homes, HostCleanHome{id, total})
}

func (w *HostCleanWorkspace) clean(id, kind string) (HostCleanResult, int64) {
	item := id + ":" + kind
	const stuck = "有的东西没删掉（属主不对，或者正在被用）"
	var freed, onRoot int64
	why := ""
	if kind == "orca-journal" {
		n, reason := w.Journal.candidate()
		if n == 0 {
			return cleanResult(item, 0, ""), 0
		}
		if reason != "" {
			return cleanResult(item, 0, reason), 0
		}
		if w.Journal.Stuck {
			return cleanResult(item, 0, stuck), 0
		}
		w.Journal = nil
		if !w.OffRoot {
			onRoot = n
		}
		return cleanResult(item, n, ""), onRoot
	}
	chosen := w.candidates()[kind]
	drop := make([]bool, len(w.Entries))
	for _, i := range chosen {
		v := w.Entries[i]
		if v.Stuck {
			why = stuck
			continue
		}
		drop[i] = true
		freed += v.Bytes
		if !v.OffRoot && (!w.OffRoot || kind == "tmp") {
			onRoot += v.Bytes
		}
	}
	kept := w.Entries[:0]
	for i, v := range w.Entries {
		if !drop[i] {
			kept = append(kept, v)
		}
	}
	clear(w.Entries[len(kept):])
	w.Entries = kept
	return cleanResult(item, freed, why), onRoot
}

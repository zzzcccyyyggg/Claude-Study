package workspace

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ManagedMarker is local to the in-memory model. No generated text is
// installed. A distinct, complete marker line must occur in the first five.
const ManagedMarker = "# offline workspace display"

func trimManaged(s string) string {
	return strings.TrimFunc(s, func(c rune) bool {
		return unicode.IsSpace(c) || c == 0x1f
	})
}

// splitManagedLine counts blank lines and treats CRLF as one boundary.
func splitManagedLine(rest string) (string, string) {
	end := strings.IndexAny(rest, "\n\r\v\f\x1c\x1d\x1e\u0085\u2028\u2029")
	if end < 0 {
		return rest, ""
	}
	boundary, n := utf8.DecodeRuneInString(rest[end:])
	tail := rest[end+n:]
	if boundary == '\r' {
		tail = strings.TrimPrefix(tail, "\n")
	}
	return rest[:end], tail
}

func managedHeader(s string, trim func(string) string) bool {
	for range 5 {
		line, tail := splitManagedLine(s)
		if trim(line) == ManagedMarker {
			return true
		}
		if tail == "" {
			break
		}
		s = tail
	}
	return false
}

func managedTemplateOK(s string) bool {
	return len(s) <= 4096 && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func finishManagedPreview(text string) (string, error) {
	for _, token := range []string{"WSUSER", "WSHOME", "wsNN", "PORT", "RDPEXT", "NOVNCEXT", "NOVNCLOCALE", "NOVNCCURSOR", "10.200.N.", "CPUQUOTA", "MEMHIGH", "MEMMAX", "MEMFILES", "TASKSMAX", "OPENTCP"} {
		if strings.Contains(text, token) {
			return "", ErrInvalid
		}
	}
	if !managedHeader(text, strings.TrimSpace) {
		return "", ErrInvalid
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text, nil
}

func languagePreview(o DesktopObservation) string {
	if o.useTranslation() {
		return "# noVNC language: zh_CN"
	}
	return "# noVNC language: packaged"
}

// ManagedPreview uses inventory numbers and an optional synthetic label.
// Home labels are not filesystem paths. Only comment lines are accepted.
type ManagedPreview struct {
	ID        string             `json:"id"`
	Label     string             `json:"label,omitempty"`
	PortGroup int                `json:"portGroup"`
	Port      int                `json:"port"`
	CPUs      int                `json:"cpus"`
	MemoryMB  int                `json:"memoryMB"`
	Desktop   DesktopObservation `json:"desktop"`
}

func RenderManagedPreview(template string, v ManagedPreview) (string, error) {
	if !managedTemplateOK(template) || !commandID(v.ID) || v.PortGroup < 0 || v.PortGroup > 3 {
		return "", ErrInvalid
	}
	for rest := template; rest != ""; {
		line, tail := splitManagedLine(rest)
		line = trimManaged(line)
		if line != "" && (!strings.HasPrefix(line, "#") || strings.HasPrefix(line, "#!")) {
			return "", ErrInvalid
		}
		rest = tail
	}
	low := 6768 + 1000*v.PortGroup
	if v.Port < low || v.Port > low+7 || v.CPUs < 0 || v.CPUs > 1024 || v.MemoryMB < 0 || v.MemoryMB > 16<<20 {
		return "", ErrInvalid
	}
	if v.CPUs == 0 {
		v.CPUs = 2
	}
	if v.MemoryMB == 0 {
		v.MemoryMB = 3072
	}
	if v.Label != "" && !validUser(v.Label) || v.Label == "" && (strings.Contains(template, "WSUSER") || strings.Contains(template, "WSHOME")) {
		return "", ErrInvalid
	}
	core, files := resourceQuotas(v.CPUs, v.MemoryMB)
	slot := int(v.ID[3] - '1')
	num := strconv.Itoa
	result := strings.NewReplacer(
		"WSHOME", "home-"+v.Label, "WSUSER", v.Label, "wsNN", v.ID,
		"RDPEXT", num(33890+slot), "NOVNCEXT", num(35890+slot), "PORT", num(v.Port),
		"10.200.N.", "10.200."+num(slot)+".",
		"CPUQUOTA", num(core.CPUPercent)+"%", "MEMHIGH", num(core.MemoryHighMB)+"M",
		"MEMMAX", num(v.MemoryMB)+"M", "MEMFILES", num(files.MemoryMaxMB)+"M",
		"TASKSMAX", num(core.TasksMax),
		"NOVNCLOCALE", languagePreview(v.Desktop), "NOVNCCURSOR", "# noVNC cursor: packaged",
	).Replace(template)
	return finishManagedPreview(result)
}

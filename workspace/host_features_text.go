package workspace

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// HostFeatures describes an installation file. It grants no permissions.
type HostFeatures struct {
	Comm        CommFeatures    `json:"comm"`
	Compute     ComputeFeatures `json:"compute"`
	MaxStations int             `json:"max_stations"`
}

type CommFeatures struct {
	Comm    bool `json:"comm"`
	Private bool `json:"private"`
	Group   bool `json:"group"`
	Valid   bool `json:"valid"`
}

type ComputeFeatures struct {
	Enabled bool     `json:"enabled"`
	Tiers   []string `json:"tiers"`
	Valid   bool     `json:"valid"`
}

const ComputeMaxStations = 3

type featureLine struct {
	count int
	value string
}

type featureLines struct {
	comm, compute, stations featureLine
}

// Only LF starts another line. Only ASCII spaces and tabs are permitted
// around the key. Other lines in a full limits.conf belong to other parsers.
func scanFeatureLines(text string) featureLines {
	var all featureLines
	for line := range strings.SplitSeq(text, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		var field *featureLine
		switch strings.Trim(key, " \t") {
		case "COMM":
			field = &all.comm
		case "COMPUTE":
			field = &all.compute
		case "COMPUTE_STATIONS":
			field = &all.stations
		default:
			continue
		}
		field.count++
		field.value = value
	}
	return all
}

func featureTrim(s string) string {
	// Python str.strip also includes the four ASCII information separators.
	return strings.TrimFunc(s, func(c rune) bool {
		return unicode.IsSpace(c) || 0x1c <= c && c <= 0x1f
	})
}

func (line featureLine) options(known []string, trim func(string) string) ([]string, bool) {
	if line.count != 1 {
		return []string{}, line.count == 0
	}
	value := trim(line.value)
	if value == "off" {
		return []string{}, true
	}
	seen := make([]string, 0, len(known))
	for raw := range strings.SplitSeq(value, ",") {
		name := trim(raw)
		if !slices.Contains(known, name) || slices.Contains(seen, name) {
			return []string{}, false
		}
		seen = append(seen, name)
	}
	return seen, true
}

func (line featureLine) communication(trim func(string) string) CommFeatures {
	if line.count == 0 {
		return CommFeatures{Comm: true, Private: true, Group: true, Valid: true}
	}
	items, valid := line.options([]string{"private", "group"}, trim)
	return CommFeatures{Comm: len(items) > 0, Private: slices.Contains(items, "private"),
		Group: slices.Contains(items, "group"), Valid: valid}
}

func orderedTiers(tiers []string) []string {
	out := []string{}
	for _, name := range []string{"task", "script", "native"} {
		if slices.Contains(tiers, name) {
			out = append(out, name)
		}
	}
	return out
}

func (line featureLine) computation(trim func(string) string) ComputeFeatures {
	tiers, valid := line.options([]string{"task", "script", "native"}, trim)
	if len(tiers) > 0 && !slices.Contains(tiers, "task") {
		return ComputeFeatures{Tiers: []string{}}
	}
	return ComputeFeatures{Enabled: len(tiers) > 0, Tiers: orderedTiers(tiers), Valid: valid}
}

func (line featureLine) stationCount(trim func(string) string) int {
	if line.count == 0 {
		return ComputeMaxStations
	}
	if value := trim(line.value); line.count == 1 && (value == "2" || value == "3") {
		return int(value[0] - '0')
	}
	return 1
}

func (all featureLines) parse(trim func(string) string) HostFeatures {
	return HostFeatures{Comm: all.comm.communication(trim), Compute: all.compute.computation(trim),
		MaxStations: all.stations.stationCount(trim)}
}

// ParseHostFeatures reads all three independent settings from supplied text.
// ParseHostProfile enforces the separate restrictions on portable host imports.
func ParseHostFeatures(text string) HostFeatures {
	return scanFeatureLines(text).parse(featureTrim)
}

func ParseCommFeatures(text string) CommFeatures {
	return scanFeatureLines(text).comm.communication(featureTrim)
}

func ParseComputeFeatures(text string) ComputeFeatures {
	return scanFeatureLines(text).compute.computation(featureTrim)
}

func ParseComputeStations(text string) int {
	return scanFeatureLines(text).stations.stationCount(featureTrim)
}

// The logical file in a ManagedFiles snapshot uses the same read bound and
// UTF-8 replacement rules as other managed files. No host paths are opened.
func featureText(files *ManagedFiles) string {
	if files == nil {
		return ""
	}
	text, _ := files.ReadText("limits.conf", ManagedReadLimit)
	return text
}

func ReadHostFeatures(files *ManagedFiles) HostFeatures {
	return ParseHostFeatures(featureText(files))
}

func ReadCommFeatures(files *ManagedFiles) CommFeatures {
	return ParseCommFeatures(featureText(files))
}

func ReadComputeFeatures(files *ManagedFiles) ComputeFeatures {
	return ParseComputeFeatures(featureText(files))
}

func ReadComputeStations(files *ManagedFiles) int {
	return ParseComputeStations(featureText(files))
}

func (c CommFeatures) Value() string {
	if !c.Comm || !c.Private && !c.Group {
		return "off"
	}
	if !c.Private {
		return "group"
	}
	if !c.Group {
		return "private"
	}
	return "private,group"
}

func (c CommFeatures) Describe() string {
	if !c.Valid {
		return "limits.conf 里的 COMM 写得不对，通讯区先按没装处理"
	}
	if !c.Comm {
		return "这台服务器安装时没有选通讯区"
	}
	var names []string
	if c.Private {
		names = append(names, "私聊")
	}
	if c.Group {
		names = append(names, "群聊")
	}
	return "通讯区里装了" + strings.Join(names, "、")
}

func (c ComputeFeatures) Value() string {
	if !c.Enabled {
		return "off"
	}
	return strings.Join(orderedTiers(c.Tiers), ",")
}

// Describe preserves the caller's tier order. Only manually constructed
// records can contain a tier outside the description vocabulary.
func (c ComputeFeatures) Describe() (string, error) {
	if !c.Valid {
		return "limits.conf 里的 COMPUTE 写得不对，本地算力站先按没装处理", nil
	}
	if !c.Enabled {
		return "这台服务器安装时没有选本地算力站", nil
	}
	names := make([]string, 0, len(c.Tiers))
	for _, tier := range c.Tiers {
		switch tier {
		case "task":
			names = append(names, "固定任务")
		case "script":
			names = append(names, "受控程序")
		case "native":
			names = append(names, "原生运行")
		default:
			return "", ErrInvalid
		}
	}
	return "本地算力站最多开到：" + strings.Join(names, "、"), nil
}

func (f HostFeatures) LimitsText() []byte {
	return fmt.Appendf(nil, "COMM=%s\nCOMPUTE=%s\nCOMPUTE_STATIONS=%d\n", f.Comm.Value(), f.Compute.Value(), f.MaxStations)
}

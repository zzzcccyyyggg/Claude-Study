package wxbridge

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"
)

// FileSnapshot uses a relative synthetic key, never a physical file name.
// Size is inferred from Data when omitted. An absent payload cannot match a file.
type FileSnapshot struct {
	Key      string `json:"key"`
	Size     int    `json:"size,omitempty"`
	Modified int64  `json:"modified,omitempty"`
	Data     []byte `json:"data,omitempty"`
}

type FileCategory struct {
	Category string `json:"category"`
	Count    int    `json:"count"`
	Bytes    int    `json:"bytes"`
}

var (
	fixtureHex   = regexp.MustCompile(`(?i)^[0-9a-f]{16,}$`)
	fixtureMonth = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}$`)
	fixtureExt   = regexp.MustCompile(`^\.[a-z0-9]{1,8}$`)
)

func sampleCategory(key string) string {
	dirs := strings.Split(key, "/")
	ext := strings.ToLower(path.Ext(dirs[len(dirs)-1]))
	if !fixtureExt.MatchString(ext) {
		ext = ""
	}
	afterRoot := false
	for i, name := range dirs[:len(dirs)-1] {
		switch {
		case afterRoot || strings.HasPrefix(name, "wxid_"):
			dirs[i] = "<id>"
		case fixtureHex.MatchString(name):
			dirs[i] = "<hex>"
		case fixtureMonth.MatchString(name):
			dirs[i] = "YYYY-MM"
		default:
			switch name {
			case "xwechat_files", "downloads", "cache", "tmp", "file", "msg", "image", "home":
			default:
				dirs[i] = "<dir>"
			}
		}
		afterRoot = dirs[i] == "xwechat_files"
	}
	dirs[len(dirs)-1] = "*" + ext
	return strings.Join(dirs, "/")
}

func changedSamples(before, after []FileSnapshot, samples []FileSample, budget int, out *FileDiagResult) (map[string]bool, error) {
	if len(before)+len(after) > 4096 {
		return nil, errSample
	}
	prev := map[string]FileSnapshot{}
	found := map[string]bool{}
	categories := map[string]int{}
	for pass, list := range [][]FileSnapshot{before, after} {
		seen := map[string]bool{}
		for _, item := range list {
			key := item.Key
			if !validLabel(key) || strings.ContainsAny(key, `\:`) || strings.HasPrefix(key, "/") || key == "." || key == ".." || strings.HasPrefix(key, "../") || path.Clean(key) != key || seen[key] {
				return nil, errSample
			}
			seen[key] = true
			budget -= len(item.Data)
			if item.Size == 0 {
				item.Size = len(item.Data)
			}
			if budget < 0 || item.Size < 0 || item.Size > diagBytes || len(item.Data) > 0 && len(item.Data) != item.Size {
				return nil, errSample
			}
			if pass == 0 {
				prev[key] = item
				continue
			}
			if old, ok := prev[key]; ok && old.Size == item.Size && old.Modified == item.Modified {
				continue
			}
			out.NewBytes += item.Size
			out.NewFileCount++
			cat := sampleCategory(key)
			idx, exists := categories[cat]
			if !exists {
				idx = len(out.NewFiles)
				categories[cat] = idx
				out.NewFiles = append(out.NewFiles, FileCategory{Category: cat})
			}
			out.NewFiles[idx].Count++
			out.NewFiles[idx].Bytes += item.Size
			for _, s := range samples {
				if s.Size == item.Size && bytes.Equal(s.Data, item.Data) {
					found[s.ID] = true
				}
			}
		}
	}
	slices.SortStableFunc(out.NewFiles, func(a, b FileCategory) int { return b.Bytes - a.Bytes })
	if len(out.NewFiles) > 30 {
		out.NewFiles = out.NewFiles[:30]
	}
	return found, nil
}

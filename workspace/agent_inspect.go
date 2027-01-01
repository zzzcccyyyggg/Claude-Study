package workspace

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"
)

// AgentTreeRequest describes an explicit, read-only synthetic host tree. Root
// and Home are supplied by the caller. No default home or process directory is
// ever selected. Config is the agents.conf text recovered from the target
// installation. Owner, when supplied, is applied to every executable and
// package file that is considered usable.
type AgentTreeRequest struct {
	Root         string
	Home         string
	Config       string
	SetupVersion int
	Owner        func(os.FileInfo) bool
}

var (
	agentTreePkgRE     = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]{0,63}/)?[a-z0-9][a-z0-9._-]{0,127}$`)
	agentTreeBinRE     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	agentTreeRetiredRE = regexp.MustCompile("^[A-Za-z0-9]{8}$")
	agentTreePartRE    = regexp.MustCompile(`^[A-Za-z0-9@._+-]{1,128}$`)
)

type agentTreeConfig struct {
	pkg, bin string
}

// Keep the five configured status IDs separate from the four maintenance
// actions in setupAgents. Reading an entry never enables installation.
var agentTreeIDs = [...]string{"codex", "claude", "grok", "deepseek", "antigravity"}

// InspectAgentTree produces the four-slot snapshot consumed by
// SetAgentSnapshot. Unconfigured slots are absent. The status projection
// instead returns just the configured entries from inspectConfiguredAgents.
func InspectAgentTree(q AgentTreeRequest) (AgentSnapshot, error) {
	var out AgentSnapshot
	if q.SetupVersion < 0 || q.SetupVersion > 1000 {
		return out, ErrInvalid
	}
	root, err := offlineRoot(q.Root)
	if err != nil {
		return out, ErrInvalid
	}
	defer root.Close()
	homeName := filepath.ToSlash(q.Home)
	for part := range strings.SplitSeq(homeName, "/") {
		if !agentTreePartRE.MatchString(part) {
			return out, ErrInvalid
		}
	}
	home, err := offlineDir(root, homeName, false)
	if err != nil {
		return out, ErrInvalid
	}
	defer home.Close()
	entries := parseAgentTreeConfig(q.Config)
	delete(entries, "deepseek")
	observed := map[string]AgentStatus{}
	for _, item := range inspectConfiguredAgents(home, entries, q.Owner) {
		observed[item.ID] = item
	}
	out.SetupVersion = q.SetupVersion
	for _, slot := range setupAgents {
		item, ok := observed[slot.id]
		if !ok {
			item = AgentStatus{ID: slot.id, State: "absent"}
		}
		out.Agents = append(out.Agents, item)
	}
	return out, nil
}

func parseAgentTreeConfig(text string) map[string]agentTreeConfig {
	out := map[string]agentTreeConfig{}
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "|")
		if len(fields) != 5 {
			continue
		}
		id, pkg, bin := fields[0], fields[1], fields[3]
		if !slices.Contains(agentTreeIDs[:], id) || !agentTreeBinRE.MatchString(bin) {
			continue
		}
		if id == "antigravity" {
			if pkg != "native:antigravity" {
				continue
			}
		} else if !agentTreePkgRE.MatchString(pkg) {
			continue
		}
		if _, exists := out[id]; !exists {
			out[id] = agentTreeConfig{pkg: pkg, bin: bin}
		}
	}
	return out
}

func inspectConfiguredAgents(home *os.Root, entries map[string]agentTreeConfig, owner func(os.FileInfo) bool) []AgentStatus {
	out := make([]AgentStatus, 0, len(entries))
	if len(entries) == 0 {
		return out
	}
	versions := readAgentTreeVersions(home, owner)
	npm, npmErr := offlineDir(home, ".npm-global", false)
	if npmErr == nil {
		defer npm.Close()
	}
	for _, id := range agentTreeIDs {
		cfg, found := entries[id]
		if !found {
			continue
		}
		item := AgentStatus{ID: id}
		switch {
		case id == "antigravity":
			var info os.FileInfo
			item.State, info = agentTreeCommand(home, ".local/bin/"+cfg.bin, 1<<20, owner, false)
			v := versions.native
			if info != nil && v.version != "" && info.Size() == v.size && info.ModTime().Unix() == v.mtime {
				item.Version = &v.version
			}
		case errors.Is(npmErr, os.ErrNotExist):
			item.State = "absent"
		case npmErr != nil:
			item.State = "broken"
		default:
			minSize := int64(1)
			if id == "claude" {
				minSize = 4096
			}
			item.State, _ = agentTreeCommand(npm, "bin/"+cfg.bin, minSize, owner, true)
			pkg := "lib/node_modules/" + cfg.pkg
			if item.State == "absent" && agentPackagePresent(npm, pkg) {
				item.State = "broken"
			}
			if item.State != "absent" {
				doc := agentTreeJSON(npm, pkg, "package.json", 64<<10, owner)
				if v := agentTreeVersion(doc["version"]); v != "" {
					item.Version = &v
				}
			}
		}
		if observedCheck(versions.checkedAt) {
			item.CheckedAt = versions.checkedAt
			item.Latest = versions.latest[id]
		}
		out = append(out, item)
	}
	return out
}

// Resolve only a relative npm leaf link. Prevent even a transient ".."
// outside .npm-global before checking the resulting node_modules prefix.
func agentTreeTarget(base, link string) string {
	if link == "" || len(link) > 400 || path.IsAbs(link) {
		return ""
	}
	parts := strings.Split(base, "/")
	for part := range strings.SplitSeq(link, "/") {
		switch part {
		case ".", "":
		case "..":
			if len(parts) == 0 {
				return ""
			}
			parts = parts[:len(parts)-1]
		default:
			if !agentTreePartRE.MatchString(part) {
				return ""
			}
			parts = append(parts, part)
		}
	}
	if len(parts) < 3 || parts[0] != "lib" || parts[1] != "node_modules" {
		return ""
	}
	return strings.Join(parts, "/")
}

// Inspect one command, never executing it. Directory links and native
// command links are invalid. A dangling npm entry is present but broken.
func agentTreeCommand(root *os.Root, name string, minSize int64, owner func(os.FileInfo) bool, npm bool) (string, os.FileInfo) {
	for hop := 0; hop <= 4; hop++ {
		parent, leaf := path.Dir(name), path.Base(name)
		dir, err := offlineDir(root, parent, false)
		var info os.FileInfo
		if err == nil {
			info, err = dir.Lstat(leaf)
		}
		if err != nil {
			if dir != nil {
				dir.Close()
			}
			if hop == 0 && errors.Is(err, os.ErrNotExist) {
				return "absent", nil
			}
			return "broken", nil
		}
		if npm && runtime.GOOS != "windows" && info.Mode()&os.ModeSymlink != 0 {
			link, err := dir.Readlink(leaf)
			dir.Close()
			name = agentTreeTarget(parent, link)
			if err != nil || name == "" {
				return "broken", nil
			}
			continue
		}
		ok := info.Mode().IsRegular() && !bridgeHomeLink(info) && info.Size() >= minSize &&
			(owner == nil || owner(info)) && agentTreeExecutable(dir, leaf, info)
		dir.Close()
		if ok {
			return "ok", info
		}
		return "broken", nil
	}
	return "broken", nil
}

// The retired package sits next to its original name, including inside an
// @scope. Read names in batches, without opening packages or following links.
func agentPackagePresent(npm *os.Root, pkg string) bool {
	parent, err := offlineDir(npm, path.Dir(pkg), false)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	defer parent.Close()
	base := path.Base(pkg)
	if _, err := parent.Lstat(base); !errors.Is(err, os.ErrNotExist) {
		return true
	}
	list, err := parent.Open(".")
	if err != nil {
		return true
	}
	defer list.Close()
	prefix := "." + base + "-"
	for {
		names, err := list.Readdirnames(64)
		for _, name := range names {
			suffix, ok := strings.CutPrefix(name, prefix)
			if !ok || !agentTreeRetiredRE.MatchString(suffix) {
				continue
			}
			info, statErr := parent.Lstat(name)
			if statErr != nil {
				return !errors.Is(statErr, os.ErrNotExist)
			}
			if info.IsDir() && !bridgeHomeLink(info) {
				return true
			}
		}
		if err != nil {
			return !errors.Is(err, io.EOF)
		}
	}
}

func agentTreeJSON(root *os.Root, parent, name string, limit int, owner func(os.FileInfo) bool) map[string]json.RawMessage {
	dir, err := offlineDir(root, parent, false)
	if err != nil {
		return nil
	}
	defer dir.Close()
	file, err := offlineOwnedRead(dir, name, limit, false, owner)
	if err != nil || !utf8.Valid(file.data) {
		return nil
	}
	return agentTreeObject(file.data)
}

func agentTreeObject(raw []byte) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	return obj
}

func agentTreeVersion(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return observedVersion(value)
}

func agentTreeNumber(raw json.RawMessage) int64 {
	value := int64(-1) // Missing, null, malformed and negative all stay unusable.
	if json.Unmarshal(raw, &value) != nil {
		return -1
	}
	return value
}

type agentTreeVersions struct {
	checkedAt int64
	latest    map[string]string
	native    struct {
		version string
		size    int64
		mtime   int64
	}
}

// Each field is independently optional. A malformed latest entry cannot
// invalidate a different agent's version or a matching native file sample.
func readAgentTreeVersions(home *os.Root, owner func(os.FileInfo) bool) agentTreeVersions {
	obj := agentTreeJSON(home, ".config/workspace", "agent-versions.json", 16<<10, owner)
	out := agentTreeVersions{checkedAt: agentTreeNumber(obj["checkedAt"])}
	if observedCheck(out.checkedAt) {
		latest := agentTreeObject(obj["latest"])
		out.latest = map[string]string{}
		for _, id := range agentTreeIDs {
			out.latest[id] = agentTreeVersion(latest[id])
		}
	}
	native := agentTreeObject(agentTreeObject(obj["native"])["antigravity"])
	out.native.size = agentTreeNumber(native["size"])
	out.native.mtime = agentTreeNumber(native["mtime"])
	if out.native.size >= 0 && out.native.mtime >= 0 {
		out.native.version = agentTreeVersion(native["version"])
	}
	return out
}

package workspace

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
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
	agentTreePkgRE  = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]{0,63}/)?[a-z0-9][a-z0-9._-]{0,127}$`)
	agentTreeBinRE  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	agentTreeVerRE  = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}[0-9A-Za-z.+-]{0,40}$`)
	agentTreePartRE = regexp.MustCompile(`^[A-Za-z0-9@._+-]{1,128}$`)
)

type agentTreeConfig struct {
	id, pkg, bin string
}

type agentTreeNativeVersion struct {
	Version string `json:"version"`
	Size    int64  `json:"size"`
	Mtime   int64  `json:"mtime"`
}

type agentTreeVersions struct {
	CheckedAt int64                             `json:"checkedAt"`
	Latest    map[string]string                 `json:"latest"`
	Native    map[string]agentTreeNativeVersion `json:"native"`
}

// InspectAgentTree reads only the explicit synthetic tree in q. It mirrors the
// original agents.py status reader without running a package manager, a shell,
// or a service. A missing agents.conf entry means the agent is absent. A
// configured command whose package or executable is present but unusable is
// reported as broken.
func InspectAgentTree(q AgentTreeRequest) (AgentSnapshot, error) {
	var out AgentSnapshot
	if q.Root == "" || !filepath.IsAbs(q.Root) || filepath.Clean(q.Root) != q.Root || q.SetupVersion < 0 || q.SetupVersion > 1000 {
		return out, ErrInvalid
	}
	if err := validateAgentTreeRootPath(q.Root); err != nil {
		return out, err
	}
	root, err := os.OpenRoot(q.Root)
	if err != nil {
		return out, ErrInvalid
	}
	defer root.Close()
	if err := agentTreeRootDir(root); err != nil {
		return out, err
	}
	home, err := openAgentTreeDir(root, q.Home)
	if err != nil {
		return out, err
	}
	defer home.Close()
	configured, err := parseAgentTreeConfig(q.Config)
	if err != nil {
		return out, err
	}
	out.SetupVersion = q.SetupVersion
	versions := readAgentTreeVersions(home, q.Owner)
	for _, name := range []string{"codex", "claude", "grok", "antigravity"} {
		cfg, ok := configured[name]
		if !ok {
			out.Agents = append(out.Agents, AgentStatus{ID: name, State: "absent"})
			continue
		}
		status := inspectAgentTreeOne(home, cfg, q.Owner, versions)
		out.Agents = append(out.Agents, status)
		if status.State == "broken" {
			out.Unreadable = false
		}
	}
	return out, nil
}

func agentTreeRootDir(root *os.Root) error {
	info, err := root.Lstat(".")
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ErrInvalid
	}
	return nil
}

func validateAgentTreeRootPath(name string) error {
	volume := filepath.VolumeName(name)
	base := volume + string(filepath.Separator)
	rel, err := filepath.Rel(base, name)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ErrInvalid
	}
	current := base
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." || part == ".." {
			return ErrInvalid
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return ErrInvalid
		}
	}
	return nil
}

func openAgentTreeDir(root *os.Root, value string) (*os.Root, error) {
	if value == "" || path.IsAbs(filepath.ToSlash(value)) || strings.ContainsRune(value, '\x00') {
		return nil, ErrInvalid
	}
	clean := path.Clean(filepath.ToSlash(value))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return nil, ErrInvalid
	}
	cur := root
	parts := strings.Split(clean, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || !agentTreePartRE.MatchString(part) {
			if cur != root {
				cur.Close()
			}
			return nil, ErrInvalid
		}
		info, err := cur.Lstat(part)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			if cur != root {
				cur.Close()
			}
			return nil, ErrInvalid
		}
		next, err := cur.OpenRoot(part)
		if err != nil {
			if cur != root {
				cur.Close()
			}
			return nil, ErrInvalid
		}
		if cur != root {
			cur.Close()
		}
		cur = next
	}
	return cur, nil
}

func parseAgentTreeConfig(text string) (map[string]agentTreeConfig, error) {
	out := map[string]agentTreeConfig{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "|")
		if len(fields) != 5 {
			continue
		}
		id, pkg, bin := fields[0], fields[1], fields[3]
		if id == "deepseek" || (id != "codex" && id != "claude" && id != "grok" && id != "antigravity") || !agentTreeBinRE.MatchString(bin) {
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
			out[id] = agentTreeConfig{id: id, pkg: pkg, bin: bin}
		}
	}
	return out, nil
}

func inspectAgentTreeOne(home *os.Root, cfg agentTreeConfig, owner func(os.FileInfo) bool, versions agentTreeVersions) AgentStatus {
	if cfg.id == "antigravity" {
		status := inspectNativeAgent(home, cfg, owner, versions)
		return applyAgentTreeVersion(status, versions)
	}
	minSize := int64(0)
	if cfg.id == "claude" {
		minSize = 4096
	}
	command := path.Join(".npm-global", "bin", cfg.bin)
	final, state := resolveAgentTreeCommand(home, command)
	if state == "absent" {
		pkg := path.Join(".npm-global", "lib", "node_modules", cfg.pkg)
		if info, err := agentTreeLstat(home, pkg); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 || agentTreeRetiredPackage(home, cfg.pkg) {
			return AgentStatus{ID: cfg.id, State: "broken"}
		}
		return AgentStatus{ID: cfg.id, State: "absent"}
	}
	if state != "ok" {
		return AgentStatus{ID: cfg.id, State: "broken"}
	}
	info, err := agentTreeLstat(home, final)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !agentTreeExecutable(info) || info.Size() < minSize || owner != nil && !owner(info) {
		return AgentStatus{ID: cfg.id, State: "broken"}
	}
	version := inspectAgentTreeVersion(home, path.Join(".npm-global", "lib", "node_modules", cfg.pkg), owner)
	status := AgentStatus{ID: cfg.id, State: "ok"}
	if version != "" {
		status.Version = &version
	}
	return applyAgentTreeVersion(status, versions)
}

func inspectNativeAgent(home *os.Root, cfg agentTreeConfig, owner func(os.FileInfo) bool, versions agentTreeVersions) AgentStatus {
	name := path.Join(".local", "bin", cfg.bin)
	info, err := agentTreeLstat(home, name)
	if errors.Is(err, fs.ErrNotExist) {
		return AgentStatus{ID: cfg.id, State: "absent"}
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || !agentTreeExecutable(info) || info.Size() < 1024*1024 || owner != nil && !owner(info) {
		return AgentStatus{ID: cfg.id, State: "broken"}
	}
	status := AgentStatus{ID: cfg.id, State: "ok"}
	if seen, ok := versions.Native[cfg.id]; ok && seen.Size == info.Size() && seen.Mtime == info.ModTime().Unix() && agentTreeVerRE.MatchString(seen.Version) {
		status.Version = &seen.Version
	}
	return status
}

func resolveAgentTreeCommand(home *os.Root, start string) (string, string) {
	current := path.Clean(start)
	for hop := 0; hop <= 4; hop++ {
		info, err := agentTreeLstat(home, current)
		if errors.Is(err, fs.ErrNotExist) {
			return "", "absent"
		}
		if err != nil {
			return "", "broken"
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return current, "ok"
		}
		target, err := agentTreeReadlink(home, current)
		if err != nil || target == "" || path.IsAbs(target) {
			return "", "broken"
		}
		base := path.Dir(current)
		current = path.Clean(path.Join(base, filepath.ToSlash(target)))
		if current == "." || current == ".." || strings.HasPrefix(current, "../") || !strings.HasPrefix(current, ".npm-global/lib/node_modules/") {
			return "", "broken"
		}
	}
	return "", "broken"
}

func agentTreeLstat(home *os.Root, name string) (os.FileInfo, error) {
	clean := path.Clean(filepath.ToSlash(name))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return nil, ErrInvalid
	}
	parts := strings.Split(clean, "/")
	cur := home
	for _, part := range parts[:len(parts)-1] {
		if part == "" || part == "." || part == ".." || !agentTreePartRE.MatchString(part) {
			if cur != home {
				cur.Close()
			}
			return nil, ErrInvalid
		}
		info, err := cur.Lstat(part)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			if cur != home {
				cur.Close()
			}
			return nil, err
		}
		next, err := cur.OpenRoot(part)
		if cur != home {
			cur.Close()
		}
		if err != nil {
			return nil, err
		}
		cur = next
	}
	info, err := cur.Lstat(parts[len(parts)-1])
	if cur != home {
		cur.Close()
	}
	return info, err
}

func agentTreeReadlink(home *os.Root, name string) (string, error) {
	clean := path.Clean(filepath.ToSlash(name))
	parts := strings.Split(clean, "/")
	if len(parts) == 0 {
		return "", ErrInvalid
	}
	cur := home
	for _, part := range parts[:len(parts)-1] {
		info, err := cur.Lstat(part)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			if cur != home {
				cur.Close()
			}
			return "", err
		}
		next, err := cur.OpenRoot(part)
		if cur != home {
			cur.Close()
		}
		if err != nil {
			return "", err
		}
		cur = next
	}
	target, err := cur.Readlink(parts[len(parts)-1])
	if cur != home {
		cur.Close()
	}
	return target, err
}

func inspectAgentTreeVersion(home *os.Root, pkg string, owner func(os.FileInfo) bool) string {
	name := path.Join(pkg, "package.json")
	info, err := agentTreeLstat(home, name)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > 64<<10 || owner != nil && !owner(info) {
		return ""
	}
	raw, err := agentTreeReadFile(home, name)
	if err != nil || len(raw) > 64<<10 {
		return ""
	}
	var doc struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &doc) != nil || !agentTreeVerRE.MatchString(doc.Version) {
		return ""
	}
	return doc.Version
}

func agentTreeReadFile(home *os.Root, name string) ([]byte, error) {
	clean := path.Clean(filepath.ToSlash(name))
	parts := strings.Split(clean, "/")
	cur := home
	for _, part := range parts[:len(parts)-1] {
		info, err := cur.Lstat(part)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			if cur != home {
				cur.Close()
			}
			return nil, err
		}
		next, err := cur.OpenRoot(part)
		if cur != home {
			cur.Close()
		}
		if err != nil {
			return nil, err
		}
		cur = next
	}
	f, err := cur.Open(parts[len(parts)-1])
	if cur != home {
		cur.Close()
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, (64<<10)+1))
}

func agentTreeExecutable(info os.FileInfo) bool {
	if runtime.GOOS == "windows" {
		return info.Mode().IsRegular()
	}
	return info.Mode()&0o111 != 0
}

func applyAgentTreeVersion(status AgentStatus, versions agentTreeVersions) AgentStatus {
	if versions.CheckedAt > 0 && versions.CheckedAt < 1<<40 {
		status.CheckedAt = versions.CheckedAt
		status.Latest = versions.Latest[status.ID]
	}
	return status
}

func readAgentTreeVersions(home *os.Root, owner func(os.FileInfo) bool) agentTreeVersions {
	out := agentTreeVersions{Latest: map[string]string{}, Native: map[string]agentTreeNativeVersion{}}
	name := path.Join(".config", "workspace", "agent-versions.json")
	info, err := agentTreeLstat(home, name)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() > 16<<10 || owner != nil && !owner(info) {
		return out
	}
	raw, err := agentTreeReadFile(home, name)
	if err != nil || len(raw) > 16<<10 {
		return out
	}
	var doc struct {
		CheckedAt int64                             `json:"checkedAt"`
		Latest    map[string]string                 `json:"latest"`
		Native    map[string]agentTreeNativeVersion `json:"native"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return out
	}
	if doc.CheckedAt > 0 && doc.CheckedAt < 1<<40 {
		out.CheckedAt = doc.CheckedAt
	}
	for id, version := range doc.Latest {
		if (id == "codex" || id == "claude" || id == "grok" || id == "antigravity") && agentTreeVerRE.MatchString(version) {
			out.Latest[id] = version
		}
	}
	if value, ok := doc.Native["antigravity"]; ok && agentTreeVerRE.MatchString(value.Version) && value.Size >= 0 && value.Mtime >= 0 {
		out.Native["antigravity"] = value
	}
	return out
}

func agentTreeRetiredPackage(home *os.Root, pkg string) bool {
	base := path.Base(pkg)
	parent := path.Join(".npm-global", "lib", "node_modules")
	root, err := openAgentTreeDir(home, parent)
	if err != nil {
		return false
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "."+base+"-") || len(name) != len(base)+10 || !entry.IsDir() {
			continue
		}
		ok := true
		for _, r := range name[len(base)+2:] {
			if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

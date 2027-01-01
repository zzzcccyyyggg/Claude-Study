// compute-station is the recovered Windows station control entry.
//
// The original client also owns SSH registration and the long-running station
// worker. This repository keeps those effects behind explicit platform
// adapters. The local control and MCP policy commands are implemented here so
// they can be tested without opening SSH, starting a broker, or touching a
// production station.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const (
	stationVersion = "1.4.1-cedar"
	usage          = "usage: compute-station pair|run|pause|resume|stop|mcp-init|mcp-check|--version"
	stateEnv       = "COMPUTE_STATION_STATE_DIR"
)

type controlState struct {
	Paused  bool `json:"paused"`
	Stopped bool `json:"stopped"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "compute-station:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		if len(args) == 0 {
			return errors.New(usage)
		}
		fmt.Println(usage)
		return nil
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("compute-station " + stationVersion)
		return nil
	}
	dir, err := stateDirectory()
	if err != nil {
		return err
	}
	switch args[0] {
	case "pause", "resume", "stop":
		if len(args) != 1 {
			return errors.New(usage)
		}
		return controlAction(dir, args[0])
	case "mcp-init":
		if len(args) != 1 {
			return errors.New(usage)
		}
		_, err := ensureMCPDir(dir)
		return err
	case "mcp-check":
		if len(args) != 3 {
			return errors.New("usage: compute-station mcp-check <server> <tool>")
		}
		return authorizeMCP(dir, args[1], args[2])
	case "pair":
		if len(args) > 1 && args[1] == "--dry-run" {
			return dryRunPair(args[2:])
		}
		return errors.New("offline compute-station refuses SSH pairing and resident worker startup")
	case "run":
		return errors.New("offline compute-station refuses SSH pairing and resident worker startup")
	default:
		return errors.New(usage)
	}
}

func stateDirectory() (string, error) {
	dir := os.Getenv(stateEnv)
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, "compute-station")
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || strings.ContainsAny(dir, "\x00\r\n") {
		return "", errors.New("state directory must be an absolute clean path")
	}
	return dir, nil
}

func ensureStateDir(dir string) error {
	if err := rejectSymlinkAncestors(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := rejectSymlinkAncestors(dir); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("state directory must be a local directory")
	}
	return os.Chmod(dir, 0o700)
}

func rejectSymlinkAncestors(name string) error {
	for current := name; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return errors.New("state path cannot contain a symlink")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil
		}
	}
}

func controlAction(dir, action string) error {
	if err := ensureStateDir(dir); err != nil {
		return err
	}
	var state controlState
	if data, err := os.ReadFile(filepath.Join(dir, "control.json")); err == nil {
		// The deployed loadControl accepts unknown members and projects
		// only the two booleans on the next save. Unmarshal still rejects
		// trailing documents and invalid types for recognized fields.
		if err := json.Unmarshal(data, &state); err != nil {
			return errors.New("invalid control state")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	switch action {
	case "pause":
		state.Paused = true
	case "resume":
		state.Paused = false
	case "stop":
		state.Stopped = true
	default:
		return errors.New("unknown control action")
	}
	if err := atomicJSON(filepath.Join(dir, "control.json"), state); err != nil {
		return err
	}
	return appendAudit(dir, action)
}

func atomicJSON(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), ".compute-station-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return replaceAtomic(tmp, name)
}

func appendAudit(dir, action string) error {
	if action == "" || strings.ContainsAny(action, "\r\n\x00") {
		return errors.New("invalid audit action")
	}
	f, err := os.OpenFile(filepath.Join(dir, "audit-human.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	// Match humanAudit's sorted map keys and whole-second UTC timestamps.
	// Repeated actions each produce an entry, even within the same second.
	entry := map[string]string{"at": time.Now().UTC().Format(time.RFC3339), "action": action}
	data, err := json.Marshal(entry)
	if err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	return errors.Join(err, f.Close())
}

func ensureMCPDir(dir string) (string, error) {
	if err := ensureStateDir(dir); err != nil {
		return "", err
	}
	name := filepath.Join(dir, "mcp-auth")
	if err := rejectSymlinkAncestors(name); err != nil {
		return "", err
	}
	if err := os.MkdirAll(name, 0o700); err != nil {
		return "", err
	}
	if err := rejectSymlinkAncestors(name); err != nil {
		return "", err
	}
	info, err := os.Lstat(name)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("MCP token store must be a local directory")
	}
	if err := os.Chmod(name, 0o700); err != nil {
		return "", err
	}
	return name, nil
}

func authorizeMCP(dir, server, tool string) error {
	if !validMCPName(server) || !validMCPName(tool) {
		return errors.New("invalid local MCP server or tool name")
	}
	if forbiddenMCPTool(tool) {
		return errors.New("raw MCP token export is forbidden")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "mcp-policy.json"))
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("local MCP tool is not allowed")
	}
	if err != nil {
		return err
	}
	if len(raw) > 64<<10 {
		return errors.New("invalid local MCP policy")
	}
	var policy struct {
		Servers map[string][]string `json:"servers"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&policy); err != nil || policy.Servers == nil {
		return errors.New("invalid local MCP policy")
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("invalid local MCP policy")
	}
	for name, tools := range policy.Servers {
		if !validMCPName(name) {
			return errors.New("invalid local MCP server name")
		}
		for _, candidate := range tools {
			if !validMCPName(candidate) || forbiddenMCPTool(candidate) {
				return errors.New("invalid or forbidden local MCP tool name")
			}
		}
	}
	for _, allowed := range policy.Servers[server] {
		if allowed == tool {
			return nil
		}
	}
	return errors.New("local MCP tool is not allowed")
}

func validMCPName(name string) bool {
	if name == "" || len(name) > 160 || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func forbiddenMCPTool(tool string) bool {
	name := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, tool)
	for _, secret := range []string{"token", "credential", "secret"} {
		if !strings.Contains(name, secret) {
			continue
		}
		for _, export := range []string{"raw", "export", "get", "read", "dump", "show", "print", "list", "reveal"} {
			if strings.Contains(name, export) {
				return true
			}
		}
	}
	switch name {
	case "token", "tokens", "oauthtoken", "accesstoken", "refreshtoken", "credential", "credentials", "secret", "secrets":
		return true
	default:
		return false
	}
}

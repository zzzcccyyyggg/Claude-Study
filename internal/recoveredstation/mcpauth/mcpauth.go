package mcpauth

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

var (
	ErrDenied      = errors.New("local MCP tool is not allowed")
	ErrTokenExport = errors.New("raw MCP token export is forbidden")
)

// EnsureDir creates the local token store and restricts access to its owner.
func EnsureDir(stateDir string) (string, error) {
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(stateDir)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(parent, "mcp-auth")
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || !info.IsDir() || resolved != dir {
		return "", errors.New("MCP token store must be a local directory")
	}
	if err := ownerOnly(dir); err != nil {
		return "", err
	}
	return dir, nil
}

// Authorize checks one local tool call against the operator's policy.
// Missing policies and entries deny access. This package never reads tokens.
func Authorize(stateDir, server, tool string) error {
	if rawSecretTool(tool) {
		return ErrTokenExport
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "mcp-policy.json"))
	if errors.Is(err, os.ErrNotExist) {
		return ErrDenied
	}
	if err != nil {
		return err
	}
	var policy struct {
		Servers map[string][]string `json:"servers"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&policy); err != nil || policy.Servers == nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("invalid local MCP policy")
	}
	for name, tools := range policy.Servers {
		if strings.TrimSpace(name) == "" {
			return errors.New("invalid local MCP server name")
		}
		for _, candidate := range tools {
			if strings.TrimSpace(candidate) == "" || rawSecretTool(candidate) {
				return errors.New("invalid or forbidden local MCP tool name")
			}
		}
	}
	for _, allowed := range policy.Servers[server] {
		if tool == allowed {
			return nil
		}
	}
	return ErrDenied
}

func rawSecretTool(tool string) bool {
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
	}
	return false
}

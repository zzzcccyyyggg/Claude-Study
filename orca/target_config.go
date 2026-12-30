package orca

import (
	"bytes"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

var (
	errTargetConfig     = errors.New("bad-config")
	errTargetSelector   = errors.New("bad-worktree")
	errTargetTable      = errors.New("bad-targets")
	errNoEnvironment    = errors.New("no-orca")
	errManyEnvironments = errors.New("many-orca")
	errNoAgentTarget    = errors.New("no-target")
	errNoTargetSelector = errors.New("no-worktree")
)

type targetTree struct {
	selector, source string
	present          bool
}

// TargetConfig is the immutable, own-mode portion of a launch configuration.
// It never retains a command, executable, user-supplied title or attachment.
// Contact authorization and the roster's selected agent remain with the caller.
type TargetConfig struct {
	workspace, primary      string
	claude, codex, fallback targetTree
	chat                    *chatTable
}

func (c TargetConfig) Workspace() string { return c.workspace }
func (c TargetConfig) Default() string   { return c.primary }
func (c TargetConfig) Fallback() string  { return c.fallback.selector }

// HasPrimaryTarget tests membership, even for an explicit target which
// cannot create a terminal because its worktree was not configured.
func (c TargetConfig) HasPrimaryTarget(agent string) bool {
	if c.chat != nil {
		_, ok := c.chat.specs[agent]
		return ok
	}
	return agent == "claude" && c.claude.present || agent == "codex" && c.codex.present
}

func (c TargetConfig) tree(agent, thread string) targetTree {
	if c.chat != nil && thread == "ext-"+agent {
		return c.chat.specs[agent].tree
	}
	if !cliTarget(Receipt{Workspace: c.workspace, Agent: agent, Sender: thread}, agent) {
		return targetTree{}
	}
	// Roster slot 1 is the only private contact without a numeric suffix.
	// Other slots and groups have their own generated target tables.
	if thread != "ext-"+agent {
		return c.fallback
	}
	if agent == "codex" {
		return c.codex
	}
	return c.claude
}

// Select returns a selector, or a reason the turn must not be submitted.
// Explicit own entries do not silently fall back to a home directory.
func (c TargetConfig) Select(agent, thread string) (string, error) {
	t := c.tree(agent, thread)
	if !t.present {
		return "", errNoAgentTarget
	}
	if t.selector == "" {
		return "", errNoTargetSelector
	}
	return t.selector, nil
}

// Source reports workspace, target-home, worktree or target for a selected
// worktree, or an empty string when there is no usable selection.
func (c TargetConfig) Source(agent, thread string) string { return c.tree(agent, thread).source }

// Use exact, case-sensitive field names and reject ambiguous duplicate keys.
func targetObject(raw []byte) (map[string]json.RawMessage, bool) {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	m := make(map[string]json.RawMessage)
	for d.More() {
		key, err := d.Token()
		k, ok := key.(string)
		if err != nil || !ok || m[k] != nil {
			return nil, false
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, false
		}
		m[k] = v
	}
	return m, true
}

func targetText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// Only the two standard own-mode targets, in the same authorized environment,
// are expressible here. A customized launch must never become a command.
func explicitTarget(raw json.RawMessage, agent, global string) (targetTree, string, error) {
	fields, ok := targetObject(raw)
	if !ok {
		return targetTree{}, "", errTargetTable
	}
	directory := targetTree{present: true}
	if global != "" {
		directory.selector, directory.source = global, "worktree"
	}
	env := targetText(fields["environment"])
	if !worktreeEnvironment(env) {
		return targetTree{}, "", errTargetTable
	}
	for k, v := range fields {
		value := targetText(v)
		switch k {
		case "environment":
		case "worktree":
			if !ValidWorktree(value) {
				return targetTree{}, "", errTargetTable
			}
			directory.selector, directory.source = value, "target"
		case "mode":
			if value != "own" {
				return targetTree{}, "", errTargetTable
			}
		case "agent", "terminal", "command":
			if value != agent {
				return targetTree{}, "", errTargetTable
			}
		case "title":
			if value != "ext-"+agent {
				return targetTree{}, "", errTargetTable
			}
		default:
			return targetTree{}, "", errTargetTable
		}
	}
	return directory, env, nil
}

// ParseTargetConfig accepts config.json bytes and target-home contents, not
// filenames. environments contains only environments authorized by the caller.
// Automatic discovery needs exactly one distinct ws01..ws08. An explicit table
// may select one of those environments, but cannot establish authorization.
func ParseTargetConfig(raw []byte, environments []string, targetHome string) (TargetConfig, error) {
	return parseTargets(raw, environments, targetHome, false)
}

func parseTargets(raw []byte, environments []string, targetHome string, chat bool) (TargetConfig, error) {
	if len(raw) == 0 || bytes.Equal(bytes.Trim(raw, " \r\n\t"), []byte("null")) {
		raw = []byte("{}")
	}
	root, ok := targetObject(raw)
	if !ok {
		return TargetConfig{}, errTargetConfig
	}
	for key := range root {
		switch key {
		case "contact", "quote", "defaultTarget", "worktree", "targets":
		default:
			return TargetConfig{}, errTargetConfig
		}
	}
	global := ""
	if v := root["worktree"]; v != nil && string(v) != "null" {
		global = targetText(v)
		if !ValidWorktree(global) {
			return TargetConfig{}, errTargetSelector
		}
	}
	available := make(map[string]bool)
	for _, ws := range environments {
		if worktreeEnvironment(ws) {
			available[ws] = true
		}
	}
	c := TargetConfig{}
	table := root["targets"]
	explicit := table != nil && string(table) != "null"
	if !explicit {
		switch len(available) {
		case 0:
			return TargetConfig{}, errNoEnvironment
		case 1:
			for ws := range available {
				c.workspace = ws
			}
		default:
			return TargetConfig{}, errManyEnvironments
		}
	} else if chat {
		var err error
		c.chat, c.workspace, err = parseChatTable(table, global, available)
		if err != nil {
			return TargetConfig{}, err
		}
	} else {
		specs, ok := targetObject(table)
		if !ok || len(specs) == 0 {
			return TargetConfig{}, errTargetTable
		}
		for name, spec := range specs {
			if name != "codex" && name != "claude" {
				return TargetConfig{}, errTargetTable
			}
			tree, env, err := explicitTarget(spec, name, global)
			if err != nil || !available[env] || c.workspace != "" && env != c.workspace {
				return TargetConfig{}, errTargetTable
			}
			c.workspace = env
			if name == "codex" {
				c.codex = tree
			} else {
				c.claude = tree
			}
		}
	}
	resolved, err := ResolveWorktree(c.workspace, targetHome, global)
	if err != nil {
		return TargetConfig{}, errTargetSelector
	}
	source := "workspace"
	if global != "" {
		source = "worktree"
	} else if resolved != "path:/home/"+c.workspace {
		source = "target-home"
	}
	c.fallback = targetTree{selector: resolved, source: source, present: true}
	if !explicit {
		c.claude, c.codex = c.fallback, c.fallback
	}
	if c.chat != nil {
		c.primary = targetText(root["defaultTarget"])
		if !c.HasPrimaryTarget(c.primary) {
			c.primary = "claude"
			if !c.HasPrimaryTarget(c.primary) {
				c.primary = c.chat.names[0]
			}
		}
		return c, nil
	}
	c.primary = "claude"
	if !c.claude.present || c.codex.present && targetText(root["defaultTarget"]) == "codex" {
		c.primary = "codex"
	}
	return c, nil
}

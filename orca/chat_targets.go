package orca

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A chat target is a queue name, independent of its assistant family.
// The offline router accepts only fixed engines. No executable, launch
// string or path to a real terminal is taken from the chat configuration.
type ChatTarget struct {
	Engine, Mode, Terminal string
	tree                   targetTree
}

type chatTable struct {
	names []string
	specs map[string]ChatTarget
}

var chatName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]{0,31}$`)
var numberedPane = regexp.MustCompile(`(?i)^(claude|codex)-g?[0-9]+$`)
var deviceTarget = regexp.MustCompile(`(?i)^(con|aux|prn|nul|com[1-9]|lpt[1-9])$`)

// Keep the namespace disjoint from generated private and group titles,
// and from device files when a route is exported on Windows.
func ValidChatName(name string) bool {
	return chatName.MatchString(name) && !numberedPane.MatchString(name) && !deviceTarget.MatchString(name) &&
		(name == "claude" || !strings.EqualFold(name, "claude")) && (name == "codex" || !strings.EqualFold(name, "codex"))
}

func validChatEngine(item Receipt, engine string) bool {
	if engine != "claude" && engine != "codex" {
		return false
	}
	return item.Agent == engine || item.Agent != "claude" &&
		ValidChatName(item.Agent) && item.Sender == "ext-"+item.Agent
}

func (c TargetConfig) PrimaryNames() []string {
	if c.chat != nil {
		return slices.Clone(c.chat.names)
	}
	var out []string
	for _, a := range []string{"claude", "codex"} {
		if c.HasPrimaryTarget(a) {
			out = append(out, a)
		}
	}
	return out
}

func (c TargetConfig) Chat(name string) (ChatTarget, bool) {
	if c.chat != nil {
		t, ok := c.chat.specs[name]
		return t, ok
	}
	if !c.HasPrimaryTarget(name) {
		return ChatTarget{}, false
	}
	return ChatTarget{Engine: name, Mode: "own", Terminal: name, tree: c.tree(name, "ext-"+name)}, true
}

// This parser is only for bridge observations. External CLI launchers
// continue to use ParseTargetConfig and the two built-in targets.
func ParseChatTargets(raw []byte, environments []string, targetHome string) (TargetConfig, error) {
	return parseTargets(raw, environments, targetHome, true)
}

func parseChatTable(data json.RawMessage, global string, available map[string]bool) (*chatTable, string, error) {
	bad := func() (*chatTable, string, error) { return nil, "", errTargetTable }
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, e := d.Token(); e != nil || tok != json.Delim('{') {
		return bad()
	}
	table := &chatTable{specs: map[string]ChatTarget{}}
	seen := map[string]bool{}
	var workspace string
	for d.More() {
		k, err := d.Token()
		key, _ := k.(string)
		fold := strings.ToLower(key)
		if err != nil || !ValidChatName(key) || seen[fold] {
			return bad()
		}
		seen[fold] = true
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return bad()
		}
		m, ok := targetObject(raw)
		if !ok {
			return bad()
		}
		env := targetText(m["environment"])
		if !available[env] || workspace != "" && workspace != env {
			return bad()
		}
		workspace = env
		spec := ChatTarget{Engine: "claude", Mode: "own", Terminal: key, tree: targetTree{present: true}}
		// Explicit entries use Claude's prompt and path rules unless
		// agent is supplied, independently of the queue name.
		if v := m["agent"]; v != nil {
			a := targetText(v)
			if a != "claude" && a != "codex" || (key == "codex" || key == "claude") && a != key {
				return bad()
			}
			spec.Engine = a
		}
		if v := m["mode"]; v != nil {
			spec.Mode = targetText(v)
			if spec.Mode != "own" && spec.Mode != "attach" {
				return bad()
			}
		}
		if spec.Mode == "own" && global != "" {
			spec.tree.selector, spec.tree.source = global, "worktree"
		}
		for name, v := range m {
			value := targetText(v)
			switch name {
			case "environment", "agent", "mode":
			case "terminal":
				if spec.Mode == "own" && value != key || strings.TrimSpace(value) == "" || utf8.RuneCountInString(value) > 80 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
					return bad()
				}
				spec.Terminal = value
			case "command":
				if value != spec.Engine && !(key == "codex" && value == key && m["agent"] == nil) {
					return bad()
				}
			case "title":
				l := strings.ToLower(value)
				if value != "ext-"+key || strings.Contains(l, "wxbridge") || strings.Contains(l, "weixin") || strings.Contains(l, "wechat") {
					return bad()
				}
			case "worktree":
				if !ValidWorktree(value) {
					return bad()
				}
				spec.tree.selector, spec.tree.source = value, "target"
			default:
				return bad()
			}
		}
		table.names = append(table.names, key)
		table.specs[key] = spec
	}
	if len(table.names) == 0 {
		return bad()
	}
	return table, workspace, nil
}

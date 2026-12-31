package workspace

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

type Contact struct {
	Name   string `json:"name"`
	Agent  string `json:"agent"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}
type Group struct {
	Name    string   `json:"name"`
	Self    string   `json:"self"`
	Members []string `json:"members"`
	Agent   string   `json:"agent"`
	Model   string   `json:"model,omitempty"`
	Effort  string   `json:"effort,omitempty"`
}

func cloneGroups(groups []Group) []Group {
	out := slices.Clone(groups)
	for i := range out {
		out[i].Members = slices.Clone(out[i].Members)
	}
	return out
}
func validName(name string) bool {
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 32 || strings.TrimSpace(name) != name || strings.ContainsAny(name, "/\\()（）[]【】") {
		return false
	}
	for _, c := range name {
		if c < 32 || c == 127 {
			return false
		}
	}
	return true
}

var modelName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func profile(agent *string, model, effort string) bool {
	if *agent == "" {
		*agent = "claude"
	}
	if *agent != "claude" && *agent != "codex" || model != "" && !modelName.MatchString(model) {
		return false
	}
	switch effort {
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	case "minimal", "ultra":
		return *agent == "codex"
	}
	return false
}
func uniqueName(names map[string]bool, name string) bool {
	key := strings.ToLower(name)
	if !validName(name) || names[key] {
		return false
	}
	names[key] = true
	return true
}
func validateContacts(contacts []Contact, groups []Group) bool {
	if len(contacts) < 1 || len(contacts) > 5 || len(groups) > 5 {
		return false
	}
	names := map[string]bool{}
	for i := range contacts {
		c := &contacts[i]
		if !uniqueName(names, c.Name) || !profile(&c.Agent, c.Model, c.Effort) {
			return false
		}
	}
	for i := range groups {
		g := &groups[i]
		if !uniqueName(names, g.Name) || !validName(g.Self) || !profile(&g.Agent, g.Model, g.Effort) || len(g.Members) < 1 || len(g.Members) > 10 {
			return false
		}
		members := map[string]bool{}
		for _, name := range g.Members {
			if !uniqueName(members, name) {
				return false
			}
		}
	}
	return true
}
func sameGroup(a, b Group) bool {
	return a.Name == b.Name && a.Self == b.Self && a.Agent == b.Agent && a.Model == b.Model && a.Effort == b.Effort && slices.Equal(a.Members, b.Members)
}

// Disabled features retain their lists for a later change of profile.
func (m *Manager) SetContacts(id string, contacts []Contact, groups []Group) error {
	contacts = slices.Clone(contacts)
	groups = cloneGroups(groups)
	if !validateContacts(contacts, groups) {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.records[id]
	if r == nil {
		return ErrNotFound
	}
	f := m.features
	if r.Role != Comm || r.retired() || !f.Comm || !f.Private && !slices.Equal(r.Contacts, contacts) || !f.Group && !slices.EqualFunc(r.Groups, groups, sameGroup) {
		return ErrDenied
	}
	r.Contacts, r.Groups, r.Contact = contacts, groups, contacts[0].Name
	return nil
}

// ControlJSON is the private/public chat configuration supplied to the
// bridge. It deliberately excludes the workspace identifier and any paths.
func (m *Manager) ControlJSON(id string) ([]byte, error) {
	return m.controlJSON(id, false)
}

// InstalledControlJSON also describes existing control files on a host
// where both chat features were disabled after installation. It grants
// no access to the communication workspace.
func (m *Manager) InstalledControlJSON(id string) ([]byte, error) {
	return m.controlJSON(id, true)
}

func (m *Manager) controlJSON(id string, includeDisabled bool) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r := m.records[id]
	if r == nil {
		return nil, ErrNotFound
	}
	if !m.features.Comm && !includeDisabled || r.Role != Comm || r.retired() {
		return nil, ErrDenied
	}
	out := map[string]any{"contacts": r.Contacts}
	if !m.features.Comm || !m.features.Private {
		out["private"] = false
		out["contacts"] = []Contact{}
	}
	if !m.features.Comm || !m.features.Group {
		out["group"] = false
	} else if len(r.Groups) != 0 {
		out["groups"] = r.Groups
	}
	data, e := json.Marshal(out)
	if e != nil {
		return nil, e
	}
	return append(data, '\n'), nil
}

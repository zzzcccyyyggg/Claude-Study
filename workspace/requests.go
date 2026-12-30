package workspace

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// Decode one request object, preserving the distinction between omitted
// fields and explicit zero or null values. Reject aliases and duplicate keys.
func requestFields(raw []byte, fields map[string]any) (map[string]bool, error) {
	if !utf8.Valid(raw) {
		return nil, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	tok, e := d.Token()
	if e != nil || tok != json.Delim('{') {
		return nil, ErrInvalid
	}
	seen := map[string]bool{}
	for d.More() {
		key, e := d.Token()
		s, ok := key.(string)
		if e != nil || !ok || seen[s] || fields[s] == nil {
			return nil, ErrInvalid
		}
		var item json.RawMessage
		if d.Decode(&item) != nil || bytes.Equal(item, []byte("null")) || json.Unmarshal(item, fields[s]) != nil {
			return nil, ErrInvalid
		}
		seen[s] = true
	}
	if end, e := d.Token(); e != nil || end != json.Delim('}') {
		return nil, ErrInvalid
	}
	if _, e := d.Token(); e != io.EOF {
		return nil, ErrInvalid
	}
	return seen, nil
}

// CreateJSON uses the deployment-side request spelling and size budget.
// Empty input has the same meaning as the default work profile.
func (m *Manager) CreateJSON(raw []byte) (Record, error) {
	return m.createJSON(raw, true)
}

// AllocateJSON reserves a record. Provision and Start are separate events.
func (m *Manager) AllocateJSON(raw []byte) (Record, error) {
	return m.createJSON(raw, false)
}

func (m *Manager) createJSON(raw []byte, provision bool) (Record, error) {
	q, err := decodeCreateJSON(raw)
	if err != nil {
		return Record{}, err
	}
	return m.create(q, provision)
}

func decodeCreateJSON(raw []byte) (CreateRequest, error) {
	// A blank input selects defaults before the JSON byte budget is tested.
	if featureTrim(string(raw)) == "" {
		return CreateRequest{}, nil
	}
	if len(raw) > 512 {
		return CreateRequest{}, ErrInvalid
	}
	var q CreateRequest
	keys, e := requestFields(raw, map[string]any{
		"role": &q.Role, "target": &q.Target, "contact": &q.Contact, "user": &q.User,
		"cpus": &q.CPUs, "memoryMB": &q.MemoryMB, "requireMihomo": &q.RequireMihomo,
	})
	if e != nil || keys["cpus"] && q.CPUs == 0 || keys["memoryMB"] && q.MemoryMB == 0 ||
		keys["role"] && q.Role == "" || keys["contact"] && q.Contact == "" || keys["user"] && q.User == "" ||
		keys["requireMihomo"] && !q.RequireMihomo ||
		q.Role != Comm && (keys["target"] || keys["contact"]) {
		return CreateRequest{}, ErrInvalid
	}
	return q, nil
}

func (m *Manager) SetContactsJSON(id string, raw []byte) error {
	if len(raw) > 16384 {
		return ErrInvalid
	}
	var contacts, groups []json.RawMessage
	if _, e := requestFields(raw, map[string]any{"contacts": &contacts, "groups": &groups}); e != nil || len(contacts) < 1 || len(contacts) > 5 || len(groups) > 5 {
		return ErrInvalid
	}
	people := make([]Contact, len(contacts))
	for j, item := range contacts {
		c := &people[j]
		keys, e := requestFields(item, map[string]any{"name": &c.Name, "agent": &c.Agent, "model": &c.Model, "effort": &c.Effort})
		if e != nil || keys["agent"] && c.Agent == "" {
			return ErrInvalid
		}
	}
	rooms := make([]Group, len(groups))
	for j, item := range groups {
		g := &rooms[j]
		keys, e := requestFields(item, map[string]any{"name": &g.Name, "self": &g.Self, "members": &g.Members, "agent": &g.Agent, "model": &g.Model, "effort": &g.Effort})
		if e != nil || keys["agent"] && g.Agent == "" {
			return ErrInvalid
		}
	}
	return m.SetContacts(id, people, rooms)
}

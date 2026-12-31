package workspace

import (
	"encoding/json"
	"maps"
	"slices"
)

// LinkRule is the identity of one synthetic observation, not a rule expression.
// Unremovable only describes an unsuccessful removal (including a missing
// handle). It does not affect recognition of a row that should be kept.
type LinkRule struct {
	Channel     string `json:"channel"`
	Comm        string `json:"comm"`
	Target      string `json:"target"`
	Port        int    `json:"port,omitempty"`
	Kind        string `json:"kind"`
	Unremovable bool   `json:"unremovable,omitempty"`
}

// LinkReconcileInput contains only observations from the two owned channels.
// Current is ordered: the first copy of a desired identity survives.
type LinkReconcileInput struct {
	Unreadable   bool       `json:"unreadable,omitempty"`
	MissingTable bool       `json:"missingTable,omitempty"`
	Current      []LinkRule `json:"current,omitzero"`
	FailAdd      []LinkRule `json:"failAdd,omitempty"`
}

const (
	linkFilePort   = 2222
	maxLinkCurrent = 256
	maxLinkFailAdd = 48
	maxLinkInput   = 64 << 10
)

func (r LinkRule) identity() LinkRule {
	r.Unremovable = false
	if r.Channel == "filelink" && r.Port == 0 {
		r.Port = linkFilePort
	}
	return r
}

func (r LinkRule) valid() bool {
	return (r.Channel == "orcalink" || r.Channel == "filelink") && commandID(r.Comm) && commandID(r.Target) &&
		r.Comm != r.Target && r.identity().Port > 0 && r.Port <= 65535 &&
		(r.Kind == "new" || r.Kind == "est-out" || r.Kind == "est-back")
}

func (q LinkReconcileInput) valid(limit int) bool {
	if len(q.Current) > limit || len(q.FailAdd) > maxLinkFailAdd ||
		q.Unreadable && q.MissingTable ||
		(q.Unreadable || q.MissingTable) && (len(q.Current) != 0 || len(q.FailAdd) != 0) {
		return false
	}
	for _, r := range q.Current {
		if !r.valid() {
			return false
		}
	}
	seen := make(map[LinkRule]bool, len(q.FailAdd))
	for _, r := range q.FailAdd {
		if !r.valid() || r.Unremovable || seen[r.identity()] {
			return false
		}
		seen[r.identity()] = true
	}
	return true
}

func parseLinkRows(raw []json.RawMessage, current bool) ([]LinkRule, bool) {
	if raw == nil {
		return nil, true
	}
	keys := []string{"channel", "comm", "target", "kind", "port"}
	if current {
		keys = append(keys, "unremovable")
	}
	rows := make([]LinkRule, len(raw))
	for i, v := range raw {
		f := stateObject(v)
		r := &rows[i]
		if !f.allowed(keys) || !f.read("channel", &r.Channel) || !f.read("comm", &r.Comm) ||
			!f.read("target", &r.Target) || !f.read("kind", &r.Kind) ||
			!f.optional("unremovable", &r.Unremovable) || !f.optional("port", &r.Port) ||
			f.present("port") && r.Port == 0 {
			return nil, false
		}
		if r.Channel == "filelink" && r.Port == 0 {
			r.Port = linkFilePort
		}
	}
	return rows, true
}

// ParseLinkReconcileInput requires exact field names and non-null values at
// every level. An empty object describes a readable table with no owned rows.
func ParseLinkReconcileInput(raw []byte) (LinkReconcileInput, error) {
	if len(raw) > maxLinkInput {
		return LinkReconcileInput{}, ErrInvalid
	}
	f := stateObject(raw)
	var q LinkReconcileInput
	var current, failAdd []json.RawMessage
	if !f.allowed([]string{"unreadable", "missingTable", "current", "failAdd"}) ||
		!f.optional("unreadable", &q.Unreadable) || !f.optional("missingTable", &q.MissingTable) ||
		!f.optional("current", &current) || !f.optional("failAdd", &failAdd) ||
		len(current) > maxLinkCurrent || len(failAdd) > maxLinkFailAdd {
		return LinkReconcileInput{}, ErrInvalid
	}
	var ok bool
	if q.Current, ok = parseLinkRows(current, true); !ok {
		return LinkReconcileInput{}, ErrInvalid
	}
	if q.FailAdd, ok = parseLinkRows(failAdd, false); !ok || !q.valid(maxLinkCurrent) {
		return LinkReconcileInput{}, ErrInvalid
	}
	return q, nil
}

// FileLinkInvolved follows the enabled record even during removal. It is
// a cleanup decision, not an authorization check on either endpoint.
func (m *Manager) FileLinkInvolved(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.fileLinkInvolved(id)
}

func (m *Manager) fileLinkInvolved(id string) bool {
	if !commandID(id) {
		return false
	}
	for _, c := range m.records {
		if c.Role == Comm && c.Xfer != nil && c.Xfer.Enabled && (c.ID == id || c.Target == id) {
			return true
		}
	}
	return false
}

// WantedLinkRules returns independent values in channel, communication ID,
// then kind order. No permission or station state is changed.
func (m *Manager) WantedLinkRules() []LinkRule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.wantedLinkRules()
}

// The caller holds m.mu. Unlike a live authorization, enabled_pairs needs
// neither a running workspace nor a paired/keyed channel. A reused workspace
// number must still match the stored allocation.
func (m *Manager) wantedLinkRules() []LinkRule {
	ids := slices.Sorted(maps.Keys(m.records))
	rules := []LinkRule{}
	for _, channel := range []string{"orcalink", "filelink"} {
		for _, id := range ids {
			c := m.records[id]
			if c.Role != Comm || c.State == "destroyed" {
				continue
			}
			w := m.records[c.Target]
			if w == nil || w.Role != Work || w.State == "destroyed" || c.targetGeneration != w.generation {
				continue
			}
			port := w.Port
			if channel == "filelink" {
				if c.Xfer == nil || !c.Xfer.Enabled {
					continue
				}
				port = linkFilePort
			} else if c.Link == nil || !c.Link.Enabled {
				continue
			}
			for _, kind := range []string{"new", "est-out", "est-back"} {
				rules = append(rules, LinkRule{Channel: channel, Comm: c.ID, Target: w.ID, Port: port, Kind: kind})
			}
		}
	}
	return rules
}

// ReconcileLinks reports a single pass on synthetic inventory. It never
// modifies the caller's observation or any stored workspace.
func (m *Manager) ReconcileLinks(q LinkReconcileInput) (FWLinkReport, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.reconcileLinks(q)
}

// The caller holds m.mu, including when checking a proposed link change.
func (m *Manager) reconcileLinks(q LinkReconcileInput) (FWLinkReport, error) {
	if len(q.Current) > maxLinkCurrent {
		return FWLinkReport{}, ErrInvalid
	}
	r, _, err := m.reconcileLinkState(q)
	return r, err
}

// A failed first enable is followed by a second pass against the partially
// updated inventory. Leave room for insertions alongside undeletable rows
// without increasing the external input limit. The caller holds m.mu.
func (m *Manager) reconcileLinkState(q LinkReconcileInput) (FWLinkReport, LinkReconcileInput, error) {
	if !q.valid(maxLinkCurrent + maxLinkFailAdd) {
		return FWLinkReport{}, LinkReconcileInput{}, ErrInvalid
	}
	if q.Unreadable {
		return FWLinkReport{}, q, nil
	}
	wanted := m.wantedLinkRules()
	exists := !q.MissingTable
	r := FWLinkReport{OK: true, Table: &exists, Wanted: len(wanted)}
	if !exists {
		r.OK = len(wanted) == 0
		return r, q, nil
	}
	// Reserve space before the survivors. Each insertion goes at the front.
	first := len(wanted)
	next := LinkReconcileInput{Current: make([]LinkRule, first, first+len(q.Current)), FailAdd: slices.Clone(q.FailAdd)}
	missing := make(map[LinkRule]bool, len(wanted))
	for _, key := range wanted {
		missing[key] = true
	}
	for _, entry := range q.Current {
		key := entry.identity()
		if missing[key] {
			delete(missing, key)
		} else if entry.Unremovable {
			r.OK = false
		} else {
			r.Removed++
			continue
		}
		next.Current = append(next.Current, entry)
	}
	for _, failed := range q.FailAdd {
		key := failed.identity()
		if missing[key] {
			r.OK = false
			delete(missing, key)
		}
	}
	for _, key := range wanted {
		if missing[key] {
			first--
			next.Current[first] = key
			r.Added++
		}
	}
	next.Current = next.Current[first:]
	return r, next, nil
}

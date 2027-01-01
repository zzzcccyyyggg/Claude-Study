package workspace

import "strings"

// Route is a snapshot of a decision. It is never an authorization token.
// WorkID is taken only from the allocation, never inferred from chat text.
type Route struct {
	CommID string `json:"comm_id"`
	WorkID string `json:"work_id"`
	Agent  string `json:"agent"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// Manager lock must be held throughout both lookup and the operation.
func (m *Manager) endpoints(id string) (*unit, *unit, error) {
	c := m.records[id]
	if c == nil {
		return nil, nil, ErrNotFound
	}
	if c.Role != Comm || c.retired() || !m.features.Comm {
		return nil, nil, ErrDenied
	}
	w := m.records[c.Target]
	if w == nil || w.Role != Work || w.retired() || w.generation != c.targetGeneration {
		return nil, nil, ErrDenied
	}
	return c, w, nil
}

// ValidTarget checks the original allocation identity even while stopped.
func (m *Manager) ValidTarget(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, _, e := m.endpoints(id)
	return e == nil
}
func (m *Manager) EnableLink(id string) error { return m.enableLink(id, false) }

// ConnectLink is the atomic shortcut used by a session. Refusing it must
// leave the service observation intact since a refusal is not journalled.
func (m *Manager) ConnectLink(id string) error { return m.enableLink(id, true) }

func (m *Manager) enableLink(id string, pair bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, w, e := m.endpoints(id)
	if e != nil {
		return e
	}
	if pair && !livePair(c, w) {
		return ErrDenied
	}
	s := c.forwarder
	if failure := s.install(w.Port, "", nil); failure != nil {
		return failure
	}
	if c.State == "running" {
		s.start("", nil)
	}
	if pair && !m.routeForwarderReady(s, w.Port) {
		return ErrDenied
	}
	c.forwarder = s
	c.Link.Enabled = true
	if pair {
		c.Link.Paired = true
	}
	return nil
}
func (m *Manager) DisableLink(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.records[id]
	if c == nil {
		return ErrNotFound
	}
	if c.Role != Comm {
		return ErrDenied
	}
	*c.Link = Link{}
	_ = c.forwarder.drop("", nil)
	return nil
}
func (m *Manager) Pair(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, w, e := m.endpoints(id)
	if e != nil {
		return e
	}
	if !c.Link.Enabled || !livePair(c, w) || !m.routeForwarderReady(c.forwarder, w.Port) {
		return ErrDenied
	}
	c.Link.Paired = true
	return nil
}
func (m *Manager) authorized(id string) (*unit, error) {
	c, w, e := m.endpoints(id)
	if e != nil {
		return nil, e
	}
	if !livePair(c, w) || !c.Link.Enabled || !c.Link.Paired || !m.routeForwarderReady(c.forwarder, w.Port) {
		return nil, ErrDenied
	}
	return c, nil
}
func (m *Manager) Authorize(commID, workID string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, e := m.authorized(commID)
	if e != nil {
		return e
	}
	if c.Target != workID {
		return ErrDenied
	}
	return nil
}

// fileEndpoints checks the file component and the original allocation.
// Hold the manager lock through the operation on the returned endpoints.
func (m *Manager) fileEndpoints(id string) (*unit, *unit, error) {
	c, w, err := m.endpoints(id)
	if err != nil {
		return nil, nil, err
	}
	if !w.Components["files"] || w.pendingComponents["files"] {
		return nil, nil, ErrDenied
	}
	return c, w, nil
}

// EnableFileLink implements filelink add. It does not change the existing
// readiness observation, even when a workspace is currently stopped.
func (m *Manager) EnableFileLink(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, _, err := m.fileEndpoints(id)
	if err != nil {
		return err
	}
	c.Xfer.Enabled = true
	return nil
}

// SetFileLink replaces the entire synthetic readiness observation. File
// and conversation grants are independent and tied to the same allocation.
func (m *Manager) SetFileLink(id string, state Xfer) error {
	return m.setFileLink(id, state, false)
}

// ConnectFileLink is the single-step session shortcut. Check the entire
// request before touching either flag, including when the service is down.
func (m *Manager) ConnectFileLink(id string) error {
	return m.setFileLink(id, Xfer{Enabled: true, Keyed: true}, true)
}

func (m *Manager) setFileLink(id string, state Xfer, connect bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !state.Enabled && state.Keyed {
		return ErrInvalid
	}
	if !state.Enabled {
		c := m.records[id]
		if c == nil || c.Role != Comm {
			return ErrDenied
		}
		*c.Xfer = Xfer{}
		c.fileRegistered = false
		return nil
	}
	c, w, e := m.fileEndpoints(id)
	if e != nil {
		return e
	}
	if state.Keyed && ((!connect && !c.Xfer.Enabled) || !livePair(c, w)) {
		return ErrDenied
	}
	if state.Keyed && !c.fileRegistered && len(m.fileSummary(w, FileObservation{}).Files.Keys) >= fileGrantLimit {
		return grantLimitError()
	}
	*c.Xfer = state
	c.fileRegistered = state.Keyed
	return nil
}

// StoredFileGrant is for validating queued attachments while services are
// stopped. It cannot authorize a new read or send.
func (m *Manager) StoredFileGrant(commID, workID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, w, err := m.endpoints(commID)
	return err == nil && w.ID == workID && c.Xfer.Enabled && c.Xfer.Keyed && c.fileRegistered
}

func (m *Manager) AuthorizeFiles(commID, workID string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, w, e := m.fileEndpoints(commID)
	if e != nil {
		return e
	}
	if w.ID != workID || !livePair(c, w) || !c.Xfer.Enabled || !c.Xfer.Keyed || !c.fileRegistered {
		return ErrDenied
	}
	return nil
}
func livePair(c, w *unit) bool {
	return c.State == "running" && w.State == "running" && c.serviceLive && w.serviceLive
}
func sameName(a, b string) bool { return strings.ToLower(a) == strings.ToLower(b) }

// GroupNickname applies the control file's _no_at rule to a configured
// self or member name. It must never be applied to a sender or chat title.
func GroupNickname(s string) string {
	return strings.TrimSpace(strings.TrimLeft(s, "@＠"))
}

// ChatRoutes is the read-only roster used by the bridge and its queues.
// A pre-v35 roster keeps literal names until the next roster installation.
// Management records and exported contacts.json always retain the spelling
// entered by the operator.
type ChatRoutes struct {
	manager *Manager
	literal bool
}

func (m *Manager) ChatRoutes(literal bool) ChatRoutes {
	return ChatRoutes{manager: m, literal: literal}
}

func (v ChatRoutes) groups(groups []Group) []Group {
	if v.literal || len(groups) == 0 {
		return groups
	}
	out := cloneGroups(groups)
	for i := range out {
		g := &out[i]
		g.Self = GroupNickname(g.Self)
		if !validName(g.Self) {
			return nil
		}
		seen := map[string]bool{}
		for j, raw := range g.Members {
			g.Members[j] = GroupNickname(raw)
			if !uniqueName(seen, g.Members[j]) {
				return nil
			}
		}
	}
	return out
}

// Project makes membership comparisons during a roster change use the
// same names as live authorization. An ambiguous list grants no group.
func (v ChatRoutes) Project(record Record) Record {
	record.Groups = v.groups(record.Groups)
	return record
}

func (v ChatRoutes) Get(id string) (Record, bool) {
	record, ok := v.manager.Get(id)
	return v.Project(record), ok
}

// Resolve takes a private conversation name with an empty sender or an exact
// group name with a non-empty member name. No fallback across the two lists.
func (m *Manager) Resolve(commID, chat, sender string) (Route, error) {
	return m.ChatRoutes(false).Resolve(commID, chat, sender)
}

func (v ChatRoutes) Resolve(commID, chat, sender string) (Route, error) {
	m := v.manager
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, e := m.authorized(commID)
	if e != nil {
		return Route{}, e
	}
	if !c.bridgeEnabled() {
		return Route{}, ErrDenied
	}
	return v.rosterRoute(c, chat, sender)
}

// StoredPeer checks the owner of an existing queue on a stopped allocation.
// It does not authorize an action. Resolve still requires both services live.
func (m *Manager) StoredPeer(commID, workID, chat, sender string) bool {
	return m.ChatRoutes(false).StoredPeer(commID, workID, chat, sender)
}

func (v ChatRoutes) StoredPeer(commID, workID, chat, sender string) bool {
	m := v.manager
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, w, e := m.endpoints(commID)
	if e != nil || w.ID != workID || c.Link == nil || !c.Link.Enabled || !c.Link.Paired {
		return false
	}
	if c.State != "running" && c.State != "stopped" || w.State != "running" && w.State != "stopped" {
		return false
	}
	_, e = v.rosterRoute(c, chat, sender)
	return e == nil
}

func (v ChatRoutes) rosterRoute(c *unit, chat, sender string) (Route, error) {
	m := v.manager
	if sender == "" && m.features.Private {
		for _, person := range c.Contacts {
			if sameName(chat, person.Name) {
				return Route{c.ID, c.Target, person.Agent, person.Model, person.Effort}, nil
			}
		}
	}
	if sender != "" && m.features.Group {
		for _, g := range v.groups(c.Groups) {
			if !sameName(chat, g.Name) || sameName(sender, g.Self) {
				continue
			}
			for _, name := range g.Members {
				if sameName(sender, name) {
					return Route{c.ID, c.Target, g.Agent, g.Model, g.Effort}, nil
				}
			}
		}
	}
	return Route{}, ErrDenied
}

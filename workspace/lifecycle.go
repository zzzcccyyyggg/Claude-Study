package workspace

import "slices"

// LegalTransition describes persisted edges. Dispatchers impose their own
// admission checks even where the state store allows an idempotent write.
func LegalTransition(from, to string) bool {
	switch from {
	case "":
		return to == "allocating"
	case "destroyed":
		return to == "destroying" || to == from
	case "destroying":
		return to == "destroyed" || to == "failed" || to == from
	case "allocating", "provisioning", "stopped", "starting", "running", "stopping", "failed":
	default:
		return false
	}
	if from == to || to == "destroying" || to == "failed" {
		return true
	}
	switch to {
	case "provisioning":
		return from == "allocating" || from == "stopped" || from == "failed"
	case "stopped":
		return from == "provisioning" || from == "stopping"
	case "starting":
		return from == "running" || from == "stopped" || from == "failed"
	case "running":
		return from == "starting"
	case "stopping":
		return from == "starting" || from == "running" || from == "stopped" || from == "failed"
	}
	return false
}
func (u *unit) move(state string) {
	if !LegalTransition(u.State, state) {
		panic("internal workspace transition")
	}
	// Another management operation can replace the synthetic service set.
	// An observed start/stop installs its own new snapshot after the move.
	u.lifecycle = nil
	u.State = state
	switch state {
	case "running":
		u.serviceLive = true
		u.pendingComponents = nil
	case "stopped", "destroyed":
		u.serviceLive = false
		if state == "destroyed" {
			u.pendingComponents = nil
		}
	}
	u.history = append(u.history, state)
}
func (m *Manager) History(id string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if u := m.records[id]; u != nil {
		return slices.Clone(u.history)
	}
	return nil
}

func (m *Manager) Provision(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return ErrNotFound
	}
	switch u.State {
	case "allocating", "failed", "stopped":
	default:
		return ErrState
	}
	u.move("provisioning")
	u.move("stopped")
	return nil
}

// UpdateCapacity accepts explicit zero limits as a temporary start embargo.
func (m *Manager) UpdateCapacity(maxRunning, maxShared, availableMB int) error {
	if maxRunning < 0 || maxRunning > 8 || maxShared < 0 || maxShared > 8 || availableMB < 0 {
		return ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.limits.MaxRunning, m.limits.MaxShared, m.limits.AvailableMB = maxRunning, maxShared, availableMB
	return nil
}

// A failed desktop startup can leave the main service running. Conversely,
// a pending restart can reserve resources while the service is stopped.
func (m *Manager) Observe(id string, o Observation) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return "", ErrNotFound
	}
	if u.retired() {
		return "", ErrState
	}
	u.serviceLive = o.ServiceRunning
	return o.DerivedState(), nil
}

func (m *Manager) admit(u *unit) error {
	l := m.limits
	limit := l.MaxRunning
	if u.Role == Comm {
		if !m.features.Comm {
			return ErrDenied
		}
		limit = l.MaxShared
	}
	if limit < 0 || limit > 8 {
		return ErrInvalid
	}
	if u.serviceLive {
		return nil
	}
	count, total := 0, 0
	for _, other := range m.records {
		if other == u || other.Role != u.Role {
			continue
		}
		if other.serviceLive || other.State == "starting" || other.State == "running" || other.State == "stopping" {
			count++
			total += other.MemoryMB
		}
	}
	if count >= limit {
		return ErrCapacity
	}
	if u.Role == Comm {
		core, _ := resourceQuotas(u.CPUs, u.MemoryMB)
		if l.AvailableMB < core.MemoryHighMB+512 {
			return ErrCapacity
		}
	} else if total+u.MemoryMB > l.MemoryMB-l.ReservedMB {
		return ErrCapacity
	}
	return nil
}

// Start includes both admission and completion, serialized with all other
// transitions. A failed admission consumes no resources and adds no history.
func (m *Manager) Start(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return ErrNotFound
	}
	if !LegalTransition(u.State, "starting") {
		return ErrState
	}
	if e := m.admit(u); e != nil {
		return e
	}
	u.move("starting")
	u.move("running")
	return nil
}
func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return ErrNotFound
	}
	if !LegalTransition(u.State, "stopping") {
		return ErrState
	}
	u.move("stopping")
	u.move("stopped")
	return nil
}
func (m *Manager) Fail(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return ErrNotFound
	}
	if !LegalTransition(u.State, "failed") {
		return ErrState
	}
	u.move("failed")
	return nil
}

// Destroy retires both directions of an affected association. Retaining the
// simulated home reserves its ID, port and user even in the destroyed state.
func (m *Manager) Destroy(id string, keepHome bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return ErrNotFound
	}
	if u.State == "destroyed" && keepHome {
		return nil
	}
	u.move("destroying")
	for _, c := range m.records {
		if c.Role == Comm && (c.ID == id || c.Target == id) {
			*c.Link = Link{}
			*c.Xfer = Xfer{}
			c.fileRegistered = false
		}
	}
	u.stations = stationSet{}
	u.operatorGrants = nil
	u.move("destroyed")
	u.HomeKept = keepHome
	if !keepHome {
		delete(m.records, id)
	}
	return nil
}
func (m *Manager) SetPort(id string, port int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return ErrNotFound
	}
	switch u.State {
	case "running", "failed", "stopped":
	default:
		return ErrState
	}
	if port == u.Port && u.State != "failed" || !m.portFree(port, id) {
		return ErrInvalid
	}
	if u.State == "running" {
		u.move("starting")
		u.move("running")
	} else {
		u.move("stopping")
		u.move("stopped")
	}
	u.Port = port
	for _, c := range m.records {
		if c.Target == id && c.Link != nil && c.Link.Enabled {
			c.Link.Paired = false
		}
	}
	return nil
}

// Observation is supplied by the test harness, independently of the stored
// state. It never probes the machine running the test.
type Observation struct {
	UserExists, NetworkPresent, ServicePresent, ProxyPresent bool
	NetworkReady, ServiceRunning, ProxyRunning               bool
	ServiceInactive, ProxyInactive                           bool
	HostListeners                                            int
	Loopback, GuestListening                                 bool
}

func (o Observation) DerivedState() string {
	if !o.NetworkPresent && !o.ServicePresent && !o.ProxyPresent && !o.UserExists {
		return "absent"
	}
	if o.NetworkReady && o.ServiceRunning && o.ProxyRunning && o.HostListeners == 1 && o.Loopback && o.GuestListening {
		return "running"
	}
	if o.NetworkPresent && o.ServicePresent && o.ProxyPresent && o.ServiceInactive && o.ProxyInactive {
		return "stopped"
	}
	return "failed"
}

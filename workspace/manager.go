// Package workspace models one isolated, synthetic control plane.
// IDs and ports are inventory data. No method opens a socket, touches a
// host account, resolves a path or invokes a service.
package workspace

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	Work = "work"
	Comm = "comm"
)

var (
	ErrInvalid  = errors.New("工作区参数无效")
	ErrNotFound = errors.New("没有这个工作区")
	ErrState    = errors.New("当前状态不允许此操作")
	ErrCapacity = errors.New("没有可用的编号、端口、运行名额或内存")
	ErrDenied   = errors.New("当前没有可用的授权通道")
	ErrStation  = errors.New("算力站选择无效")
)

type Limits struct {
	CPUs, MemoryMB, ReservedMB, AvailableMB int
	MaxRunning, MaxShared                   int
	PortGroup                               int
	ReservedPorts                           []int
	UnavailableIDs                          []string
	UnavailableUsers                        []string
}
type Features struct{ Comm, Private, Group bool }
type CreateRequest struct {
	Role          string `json:"role,omitempty"`
	Target        string `json:"target,omitempty"`
	Contact       string `json:"contact,omitempty"`
	User          string `json:"user,omitempty"`
	CPUs          int    `json:"cpus,omitempty"`
	MemoryMB      int    `json:"memoryMB,omitempty"`
	RequireMihomo bool   `json:"requireMihomo,omitempty"`
}
type Link struct {
	Enabled bool `json:"enabled"`
	Paired  bool `json:"paired"`
}

// Xfer is an observation of the independent file channel. No credential is
// generated, accepted or stored by the simulator.
type Xfer struct {
	Enabled bool `json:"enabled"`
	Keyed   bool `json:"keyed"`
}
type Record struct {
	ID            string          `json:"id"`
	User          string          `json:"user"`
	Role          string          `json:"role"`
	State         string          `json:"state"`
	CIDR          string          `json:"cidr"`
	Port          int             `json:"port"`
	CPUs          int             `json:"cpus"`
	MemoryMB      int             `json:"memoryMB"`
	HomeKept      bool            `json:"homeKept"`
	EgressPending bool            `json:"egressPending,omitempty"`
	Target        string          `json:"target,omitempty"`
	Contact       string          `json:"contact,omitempty"`
	Contacts      []Contact       `json:"contacts,omitempty"`
	Groups        []Group         `json:"groups,omitempty"`
	Link          *Link           `json:"link,omitempty"`
	Xfer          *Xfer           `json:"xfer,omitempty"`
	Components    map[string]bool `json:"components"`
}

func (r Record) clone() Record {
	if r.Link != nil {
		link := *r.Link
		r.Link = &link
	}
	if r.Xfer != nil {
		v := *r.Xfer
		r.Xfer = &v
	}
	r.Components = maps.Clone(r.Components)
	r.Contacts = slices.Clone(r.Contacts)
	r.Groups = cloneGroups(r.Groups)
	return r
}

type unit struct {
	Record
	native            nativeStateInfo
	serviceLive       bool
	pendingComponents map[string]bool
	// Bind to an allocation, not just a reusable display number.
	generation, targetGeneration uint64
	history                      []string
	stations                     stationSet
	panelEdits                   panelStationSerial
	setup                        setupState
	lifecycle                    *LifecycleDetail
	fileService                  *FileObservation // last explicit, synthetic service observation
	locale                       localeState
	openPorts                    openPortSet
	operatorGrants               []int
	fileRegistered               bool // actual target registration, independent of Xfer.Keyed
	forwarder                    ForwarderState
}
type Manager struct {
	legacyOrcaReplay bool
	vmFiles          bool
	mu               sync.RWMutex
	limits           Limits
	features         Features
	profile          HostProfile
	records          map[string]*unit
	sequence         uint64
	offerSerial      uint64
}

// NewWithVMFiles enables the native file adapter for an ephemeral host.
// No command execution or general native adapter is installed.
func NewWithVMFiles() *Manager {
	m := New()
	m.vmFiles = true
	return m
}

func New() *Manager { return NewWithLimits(Limits{}) }

// Zero values use the lab host profile. Explicit negative or out-of-range
// settings fail admission instead of silently creating additional capacity.
func NewWithLimits(l Limits) *Manager {
	if l.CPUs == 0 {
		l.CPUs = 8
	}
	if l.MemoryMB == 0 {
		l.MemoryMB = 16384
	}
	if l.ReservedMB == 0 {
		l.ReservedMB = 768
	}
	if l.AvailableMB == 0 {
		l.AvailableMB = l.MemoryMB - l.ReservedMB
	}
	if l.MaxRunning == 0 {
		l.MaxRunning = 4
	}
	if l.MaxShared == 0 {
		l.MaxShared = 1
	}
	l.ReservedPorts = slices.Clone(l.ReservedPorts)
	l.UnavailableIDs = slices.Clone(l.UnavailableIDs)
	l.UnavailableUsers = slices.Clone(l.UnavailableUsers)
	return &Manager{limits: l, features: Features{true, true, true}, profile: HostProfile{CommValid: true, ComputeValid: true, Compute: true, MaxStations: 3}, records: make(map[string]*unit)}
}
func (m *Manager) Get(id string) (Record, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.records[id]
	if !ok {
		return Record{}, false
	}
	return rec.clone(), true
}
func (m *Manager) List() []Record {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Record, 0, len(m.records))
	for _, id := range slices.Sorted(maps.Keys(m.records)) {
		out = append(out, m.records[id].clone())
	}
	return out
}
func (m *Manager) SetFeatures(f Features) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.features = f
}

var userPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,15}$`)
var reservedID = regexp.MustCompile(`^ws[0-9]+f?$`)
var reservedUsers = strings.Fields("adm admin avahi backup bin colord daemon debian dnsmasq fwupd-refresh games geoclue gnats irc kernoops landscape list lp lxd mail man messagebus news nobody nogroup orca polkitd pollinate proxy pulse root rtkit saned sshd staff sudo sync sys syslog tcpdump tss ubuntu usbmux users uucp uuidd wheel whoopsie workspace wsegress wsmgr www-data xrdp")

func validUser(user string) bool {
	return userPattern.MatchString(user) && !reservedID.MatchString(user) && !slices.Contains(reservedUsers, user)
}

func (m *Manager) portFree(port int, except string) bool {
	low := 6768 + 1000*m.limits.PortGroup
	if port < low || port >= low+8 || slices.Contains(m.limits.ReservedPorts, port) {
		return false
	}
	for id, r := range m.records {
		if id != except && r.Port == port {
			return false
		}
	}
	return true
}
func (m *Manager) userFree(user string) bool {
	if slices.Contains(m.limits.UnavailableUsers, user) {
		return false
	}
	for _, r := range m.records {
		if r.User == user {
			return false
		}
	}
	return true
}

// Allocate leaves the record in allocating. Create also models successful
// provisioning. Selection and reservation share a lock, including retained IDs.
func (m *Manager) Allocate(req CreateRequest) (Record, error) { return m.create(req, false) }
func (m *Manager) Create(req CreateRequest) (Record, error)   { return m.create(req, true) }
func (m *Manager) create(q CreateRequest, provision bool) (Record, error) {
	return m.createObserved(q, provision, nil)
}

func (m *Manager) createObserved(q CreateRequest, provision bool, obs *AllocationObservation) (Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if q.Role == "" {
		q.Role = Work
	}
	if q.CPUs == 0 {
		q.CPUs = 2
	}
	if q.MemoryMB == 0 {
		q.MemoryMB = 3072
	}
	l := m.limits
	if obs != nil {
		if err := m.checkAllocationRequest(q, *obs); err != nil {
			return Record{}, err
		}
		q.RequireMihomo = q.RequireMihomo || obs.DefaultEgress || obs.DefaultWasSet
	}
	if l.PortGroup < 0 || l.PortGroup > 3 || l.ReservedMB < 0 || l.ReservedMB > 65536 || l.MemoryMB < l.ReservedMB || q.CPUs < 1 || q.CPUs > min(l.CPUs, 1024) || q.MemoryMB < 1024 || q.MemoryMB > min(l.MemoryMB-l.ReservedMB, 16<<20) {
		return Record{}, ErrInvalid
	}
	base := 6768 + l.PortGroup*1000
	for _, port := range l.ReservedPorts {
		if port < base || port >= base+8 {
			return Record{}, ErrInvalid
		}
	}
	if q.User != "" && (!validUser(q.User) || obs == nil && !m.userFree(q.User)) {
		return Record{}, ErrInvalid
	}
	u := &unit{Record: Record{
		User: q.User, Role: q.Role, Target: q.Target, CPUs: q.CPUs, MemoryMB: q.MemoryMB,
		EgressPending: q.RequireMihomo,
		Components:    map[string]bool{"desktop": true, "rdp": true, "files": true},
	}}
	switch q.Role {
	case Work:
		if q.Contact != "" || q.Target != "" {
			return Record{}, ErrInvalid
		}
	case Comm:
		target := m.records[q.Target]
		if !m.features.Comm || target == nil || target.Role != Work || target.retired() {
			return Record{}, ErrDenied
		}
		if q.Contact == "" {
			q.Contact = "主控"
		}
		if !validName(q.Contact) {
			return Record{}, ErrInvalid
		}
		u.Contact = q.Contact
		u.Contacts = []Contact{{Name: q.Contact, Agent: "claude"}}
		u.Link = &Link{}
		u.Xfer = &Xfer{}
		u.Components["wxbridge"] = true
		u.targetGeneration = target.generation
	default:
		return Record{}, ErrInvalid
	}
	id, port, err := m.selectAllocation(q.User, obs)
	if err != nil {
		return Record{}, err
	}
	u.ID, u.Port = id, port
	u.CIDR = fmt.Sprintf("10.200.%d.0/24", id[3]-'1')
	if u.User == "" {
		u.User = id
	}
	m.sequence++
	u.generation = m.sequence
	u.move("allocating")
	if provision {
		u.move("provisioning")
		u.move("stopped")
	}
	m.records[u.ID] = u
	return u.clone(), nil
}
func (u *unit) retired() bool { return u.State == "destroyed" || u.State == "destroying" }

// SetComponentLegacy reproduces the selection-only write in revisions through 15.
func (m *Manager) SetComponentLegacy(id, name string, enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.records[id]
	if r == nil {
		return ErrNotFound
	}
	if _, ok := r.Components[name]; !ok || r.retired() {
		return ErrInvalid
	}
	r.Components[name] = enabled
	if d := r.lifecycle; d != nil && r.State == "running" && (name == "desktop" || name == "rdp") {
		d.Desktop = r.setup.version >= 1 && r.Components["desktop"]
		entry := d.Desktop && r.Components["rdp"]
		d.RDP, d.RDPPort, d.RDPForward = entry, entry, entry
		d.Browser = entry && d.BrowserDeployed
	}
	return nil
}

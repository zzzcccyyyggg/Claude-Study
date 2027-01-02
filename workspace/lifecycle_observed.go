package workspace

import (
	"encoding/json"
	"slices"
)

// LifecycleDetail describes synthetic stage receipts only. No addresses,
// commands, caller-provided service names or failure text are retained.
type LifecycleDetail struct {
	Operation        string             `json:"operation,omitempty"`
	Trace            []string           `json:"trace,omitempty"`
	FailedAt         string             `json:"failedAt,omitempty"`
	Network          bool               `json:"network"`
	Port             bool               `json:"port"`
	Forward          bool               `json:"forward"`
	Enabled          bool               `json:"enabled"`
	DesktopInstalled bool               `json:"desktopInstalled"`
	Desktop          bool               `json:"desktop"`
	DesktopOK        bool               `json:"desktopOK"`
	RDP              bool               `json:"rdp"`
	RDPPort          bool               `json:"rdpPort"`
	RDPForward       bool               `json:"rdpForward"`
	BrowserDeployed  bool               `json:"browserDeployed"`
	Browser          bool               `json:"browser"`
	Files            *FileServiceStatus `json:"files,omitempty"`
}

// OrcaLifecycleObservation is returned only when explicitly requested.
type OrcaLifecycleObservation struct {
	Active     *bool          `json:"active"`
	Forwarder  ForwarderState `json:"forwarder"`
	Trace      []string       `json:"trace"`
	Reconciled *FWLinkReport  `json:"reconciled,omitempty"`
}

// LifecycleView projects the stored state independently from the state
// derived from the services. A residual main service consumes capacity.
type LifecycleView struct {
	LinkUpdate *OrcaLifecycleObservation `json:"linkUpdate,omitempty"`
	Record
	DerivedState string          `json:"derivedState"`
	ServiceLive  bool            `json:"serviceLive"`
	FailedStep   *string         `json:"failedStep"`
	Lifecycle    LifecycleDetail `json:"lifecycle"`
	Changed      bool            `json:"-"`
}

type lifecycleReceipt struct {
	observeLinks                                 bool
	forwarderFault                               string
	inventory                                    *LinkReconcileInput
	files                                        *FileObservation
	failAt                                       string
	exitCode                                     int
	firewallFailed, controlChanged, browserReady bool
}

func parseLifecycle(raw []byte, start bool, deployed bool) (lifecycleReceipt, error) {
	q := lifecycleReceipt{exitCode: 1, browserReady: deployed}
	if len(raw) == 0 {
		return q, nil
	}
	if len(raw) > 65<<10 {
		return q, badLifecycleInput()
	}
	var inventory, files json.RawMessage
	fields := map[string]any{"failAt": &q.failAt, "exitCode": &q.exitCode, "observeLinks": &q.observeLinks, "forwarderFault": &q.forwarderFault}
	if start {
		fields["linkInventory"] = &inventory
		fields["firewallFailed"] = &q.firewallFailed
		fields["controlChanged"] = &q.controlChanged
		fields["browserReady"] = &q.browserReady
		fields["files"] = &files
	}
	seen, err := requestFields(raw, fields)
	if err != nil || len(raw)-len(inventory) > 1024 {
		return q, badLifecycleInput()
	}
	if seen["files"] {
		q.files = parseFileService(files)
		if q.files == nil || q.failAt != "" || q.firewallFailed {
			return q, badLifecycleInput()
		}
	}
	if seen["forwarderFault"] && (q.failAt != "" || start && !oneOfCommandWords(q.forwarderFault, "write", "conflict", "reload", "enable", "start", "inactive") || !start && q.forwarderFault != "stop") {
		return q, badLifecycleInput()
	}
	if seen["linkInventory"] {
		v, e := ParseLinkReconcileInput(inventory)
		if e != nil || !q.observeLinks {
			return q, badLifecycleInput()
		}
		q.inventory = &v
	}
	if q.exitCode < 1 || q.exitCode > 255 || seen["exitCode"] && q.failAt == "" || seen["failAt"] && q.failAt == "" {
		return q, badLifecycleInput()
	}
	return q, nil
}

func (u *unit) liveDetail() LifecycleDetail {
	if u.lifecycle != nil {
		d := *u.lifecycle
		d.Trace = slices.Clone(d.Trace)
		return d
	}
	// Earlier event revisions have no component receipts. Reconstruct
	// their known successful defaults from the record.
	live := u.serviceLive
	desktop := live && u.setup.version >= 1 && u.Components["desktop"]
	rdp := desktop && u.Components["rdp"]
	return LifecycleDetail{
		Network: live || u.State == "stopped" && slices.Contains(u.history, "running"),
		Port:    live, Forward: live, Enabled: live, Desktop: desktop,
		RDP: rdp, RDPPort: rdp, RDPForward: rdp,
	}
}

func (u *unit) lifecycleView() LifecycleView {
	d := u.liveDetail()
	if u.fileService != nil {
		files := u.fileService.status(fileMetadata(u.Record).Unit.Name)
		d.Files = &files
	}
	d.DesktopInstalled = u.setup.version >= 1
	d.DesktopOK = d.DesktopInstalled && (!u.Components["desktop"] ||
		d.Desktop && (!u.Components["rdp"] || d.RDP && d.RDPPort && d.RDPForward && (!d.BrowserDeployed || d.Browser)))
	present := u.State != "allocating"
	obs := Observation{UserExists: present, NetworkPresent: present, ServicePresent: present, ProxyPresent: present,
		NetworkReady: d.Network, ServiceRunning: u.serviceLive, ServiceInactive: !u.serviceLive,
		ProxyRunning: d.Forward, ProxyInactive: !d.Forward, GuestListening: d.Port}
	if d.Forward {
		obs.HostListeners, obs.Loopback = 1, true
	}
	v := LifecycleView{Record: u.clone(), ServiceLive: u.serviceLive, DerivedState: obs.DerivedState(), Lifecycle: d}
	if u.State == "destroyed" {
		v.DerivedState = "destroyed"
	} else if v.DerivedState == "running" && d.DesktopInstalled && !d.DesktopOK {
		v.DerivedState = "failed"
	}
	if u.State == "failed" && u.setup.failureIndex == len(u.history) {
		step := u.setup.failedStep
		v.FailedStep = &step
	}
	return v
}

// LifecycleStatus never starts a service or clears an earlier diagnosis.
func (m *Manager) LifecycleStatus(id string) (LifecycleView, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if u := m.records[id]; u != nil {
		return u.lifecycleView(), nil
	}
	return LifecycleView{}, ErrNotFound
}

type lifecycleStage struct{ key, label string }

func (u *unit) stages(start bool, q lifecycleReceipt) []lifecycleStage {
	var phases []lifecycleStage
	add := func(key, label string) { phases = append(phases, lifecycleStage{key, label}) }
	if !start {
		// Even disabled desktop components may have residual units.
		if u.setup.version >= 1 {
			add("browser", "停止转发")
			add("rdp-forward", "停止转发")
			add("rdp", "停止服务")
			add("desktop", "停止服务")
		}
		add("forward", "停止转发")
		add("service", "停止服务")
		add("disable", "停用单元")
		return phases
	}
	if u.Role == Comm {
		add("control", "微信桥开关")
		if q.controlChanged {
			add("reload", "重载 systemd")
		}
	}
	add("network", "网络")
	add("isolation", "网络隔离")
	add("service", "工作区服务")
	add("environment", "环境变量")
	add("port", "端口")
	add("forward", "转发")
	if u.setup.version >= 1 && u.Components["desktop"] {
		add("desktop", "桌面服务")
		if u.Components["rdp"] {
			add("rdp", "桌面服务")
			add("rdp-port", "桌面服务")
			add("rdp-forward", "桌面转发")
			if q.browserReady {
				add("browser", "桌面转发")
			}
		}
	}
	add("enable", "启用单元")
	return phases
}

func (d *LifecycleDetail) complete(u *unit, key string, start bool) {
	switch key {
	case "network":
		d.Network = true
	case "service":
		u.serviceLive = start
		if !start {
			d.Port = false
		}
	case "port":
		d.Port = true
	case "forward":
		d.Forward = start
	case "desktop":
		d.Desktop = start
	case "rdp":
		d.RDP = start
		if !start {
			d.RDPPort = false
		}
	case "rdp-port":
		d.RDPPort = true
	case "rdp-forward":
		d.RDPForward = start
	case "browser":
		d.Browser = start
	case "enable", "disable":
		d.Enabled = start
	}
}

// StartObserved and StopObserved consume a single simulated attempt. An
// admission failure leaves the previous snapshot and history untouched.
func (m *Manager) StartObserved(id string, raw []byte) (LifecycleView, error) {
	return m.transitionObserved(id, raw, true)
}
func (m *Manager) StopObserved(id string, raw []byte) (LifecycleView, error) {
	return m.transitionObserved(id, raw, false)
}

func (m *Manager) transitionObserved(id string, raw []byte, start bool) (LifecycleView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.records[id]
	if u == nil {
		return LifecycleView{}, ErrNotFound
	}
	before := u.lifecycleView()
	d := before.Lifecycle
	d.Files = nil // derived independently of the main service stages
	q, err := parseLifecycle(raw, start, d.BrowserDeployed)
	if err != nil {
		return before, err
	}
	if u.Role != Comm && (q.forwarderFault != "" || q.inventory != nil) {
		return before, badLifecycleInput()
	}
	if q.files != nil && !u.Components["files"] {
		return before, badLifecycleInput()
	}
	stages := u.stages(start, q)
	if q.controlChanged && u.Role != Comm || q.failAt != "" && !slices.ContainsFunc(stages, func(stage lifecycleStage) bool { return stage.key == q.failAt }) {
		return before, badLifecycleInput()
	}
	begin, end, op := "stopping", "stopped", "stop"
	if start {
		begin, end, op = "starting", "running", "start"
	}
	if !LegalTransition(u.State, begin) {
		return before, ErrState
	}
	if start {
		low := 6768 + m.limits.PortGroup*1000
		if u.Port < low || u.Port >= low+8 {
			return before, &SetupError{3, "端口", "端口不在这台服务器的端口组里，先执行 workspace-ctl port-group"}
		}
		if q.firewallFailed {
			return before, &SetupError{3, "整机准备", "防火墙基线不在"}
		}
		if err = m.admit(u); err != nil {
			return before, err
		}
	}
	// Admission and the first state write are serialized with all other
	// allocations. Completed stages remain in force on the first error.
	u.move(begin)
	link := OrcaLifecycleObservation{Trace: []string{}}
	d.Trace, d.Operation, d.FailedAt = nil, op, ""
	for _, stage := range stages {
		if !start && stage.key == "forward" {
			// files.stop precedes the Orca and main forwarders.
			u.fileService = nil
			if failure := m.stopForwarder(u, q.forwarderFault, &link.Trace); failure != nil {
				d.FailedAt = "orcalink"
				u.failLifecycle(failure)
				err = failure
				break
			}
		}
		d.Trace = append(d.Trace, stage.key)
		if start && stage.key == "desktop" && q.browserReady {
			d.BrowserDeployed = true
		}
		if stage.key == q.failAt && (start || q.exitCode != 5) {
			d.FailedAt = stage.key
			failure := lifecycleFailure(stage.label)
			u.failLifecycle(failure)
			err = failure
			break
		}
		d.complete(u, stage.key, start)
	}
	if err == nil && start {
		// files.start runs after enable, even when already running.
		// Its outcome does not gate the main service or the forwarder.
		u.fileService = q.files
		link.Active = m.ensureForwarderWithReconcile(u, q.forwarderFault, &link.Trace, func() {
			obs := q.inventory
			if obs == nil {
				obs = &LinkReconcileInput{Current: m.wantedLinkRules()}
			}
			r, _ := m.reconcileLinks(*obs)
			link.Reconciled = &r
			link.Trace = append(link.Trace, "reconcile")
		})
	}
	if err == nil {
		u.move(end)
	}
	u.lifecycle = &d
	after := u.lifecycleView()
	if q.observeLinks {
		link.Forwarder = u.forwarder
		after.LinkUpdate = &link
	}
	after.Changed = true
	return after, err
}

package main

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"wscompute/station"
	"wscompute/workspace"
)

type adminInput struct {
	Argv    []string        `json:"argv"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

func adminFailure(code int, step, msg string) row {
	return row{"action": "admin", "ok": false, "code": code, "step": step, "message": msg}
}

var errUnsupported = errors.New("离线管理入口未实现此操作")

func (z *zoneSession) refreshBindings() {
	for _, r := range z.routes {
		r.wechat.SetReady(!r.yield.Blocked() && z.manager.BridgeEnabled(r.comm) && z.runtimeReady(r.comm, r.work) && z.manager.Authorize(r.comm, r.work) == nil)
	}
}

func (z *zoneSession) runtimeReady(comm, work string) bool {
	return !z.orcaRuntime.Down(comm) && !z.orcaRuntime.Down(work)
}
func (z *zoneSession) ingressReady() bool {
	return !z.yield.Blocked() && z.runtimeReady(z.comm, z.work) && z.manager.BridgeEnabled(z.comm) && z.manager.Authorize(z.comm, z.work) == nil
}

// The administrator channel accepts an argument vector, never a shell string.
// Its only targets are the in-process manager and the selected test pair.
func (z *zoneSession) admin(a *adminInput) row {
	cr, er := z.catalog.Revision(), z.egress.Revision()
	r := z.executeAdmin(a)
	if (r["ok"] == true || r["changed"] == true) && len(a.Argv) > 0 && a.Argv[0] == "filelink" {
		if cmd, err := workspace.ParseCommand(a.Argv); err == nil {
			z.forgetNewComm(cmd.ID)
		}
	}
	// Failed refreshes may still update the last error. Replay these
	// state changes even when the panel receives a failure response.
	if r["ok"] == false && (cr != z.catalog.Revision() || er != z.egress.Revision()) {
		r["changed"] = true
	}
	return r
}

func (z *zoneSession) startManaged(id string) error {
	if e := z.egress.CheckStart(id, z.manager); e != nil {
		return e
	}
	return z.manager.Start(id)
}

func (z *zoneSession) executeAdmin(a *adminInput) row {
	cmd, err := workspace.ParseCommand(a.Argv)
	var usage *workspace.UsageError
	if errors.As(err, &usage) {
		return adminFailure(usage.Code, usage.Step, usage.Message)
	}
	if err == nil && !z.legacyStationPolicy && cmd.Name == "compute" {
		if denied := z.computePreflight(cmd, a.Payload); denied != nil {
			return denied
		}
	}
	if err == nil && !z.legacyComponents && cmd.Name == "set-component" {
		return z.changeComponent(cmd, a.Payload)
	}
	if err == nil && !z.legacyMode && cmd.Name == "wxbridge-mode" && len(a.Payload) == 0 {
		return z.requestMode(cmd.ID, cmd.Option)
	}
	if err == nil && cmd.Name == "orcalink" && len(a.Payload) != 0 && !z.legacyOutput {
		status, _ := z.egress.Status(cmd.ID, z.now.Unix(), z.manager, &z.catalog)
		result, failure := z.manager.RunOrcaLink(cmd.ID, cmd.Option, a.Payload, status.Configured)
		r := row{"action": "admin", "ok": true, "data": result.Data}
		if failure != nil {
			r = adminFailure(failure.Code, failure.Step, failure.Message)
			if result.Changed {
				r["changed"] = true
			}
		}
		if failure == nil || failure.Code != 2 && failure.Code != 7 {
			r["forwarder"] = result.Forwarder
		}
		if len(result.Trace) > 0 {
			r["trace"] = result.Trace
		}
		if len(result.Reconciled) > 0 {
			r["reconciled"] = result.Reconciled
		}
		if result.Reassert {
			r["reassert"] = true
		}
		if result.Changed {
			z.refreshBindings()
		}
		return r
	}
	// The explicit fault payload is an offline fixture, never part of
	// ordinary filelink commands or pre-v18 journal rows.
	if err == nil && cmd.Name == "filelink" && len(a.Payload) != 0 && !z.legacyOutput {
		var observation struct {
			Observe bool `json:"observe"`
		}
		if json.Unmarshal(a.Payload, &observation) == nil && observation.Observe {
			status, _ := z.egress.Status(cmd.ID, z.now.Unix(), z.manager, &z.catalog)
			result, failure := z.manager.RunFileLink(cmd.ID, cmd.Option, a.Payload, status.Configured)
			r := row{"action": "admin", "ok": true, "data": result.Data}
			if failure != nil {
				r = adminFailure(failure.Code, failure.Step, failure.Message)
				if result.Changed {
					r["changed"] = true
				}
			}
			if len(result.Reconciled) != 0 {
				r["reconciled"] = result.Reconciled
			}
			if result.Reassert {
				r["reassert"] = true
			}
			return r
		}
		changed, failure := z.manager.ObserveFileLinkFailure(cmd.ID, cmd.Option, a.Payload)
		r := adminFailure(failure.Code, failure.Step, failure.Message)
		if changed {
			r["changed"] = true // Persist the revocation even when cleanup failed.
		}
		return r
	}
	var data any
	if err == nil {
		var before workspace.SetupView
		setup := cmd.Name == "setup" || cmd.Name == "agent" || cmd.Name == "repair-agents"
		if setup {
			before, _ = z.manager.SetupStatus(cmd.ID)
		}
		rev, cleanRev := z.orcaRuntime.Revision(), z.cleanup.Revision()
		data, err = z.applyCommand(cmd, a.Payload)
		if err != nil && !z.legacyStationPolicy && cmd.Name == "compute" {
			if failure := z.computeFailure(cmd, a.Payload, err); failure != nil {
				return failure
			}
		}
		var ports *workspace.OpenPortError
		if errors.As(err, &ports) {
			return adminFailure(ports.Code, ports.Step, ports.Message)
		}
		var alloc *workspace.AllocationError
		if errors.As(err, &alloc) {
			return adminFailure(alloc.Code, alloc.Step, alloc.Message)
		}
		var se *workspace.SetupError
		if errors.As(err, &se) {
			failure := adminFailure(se.Code, se.Step, se.Message)
			after, _ := z.manager.SetupStatus(cmd.ID)
			changed := false
			switch v := data.(type) {
			case workspace.LifecycleView:
				changed = v.Changed
			case workspace.ProvisionResult:
				changed = v.Changed
			case workspace.RetireResult:
				changed = v.Changed
			case workspace.PortMigration:
				changed = v.Changed
			case workspace.PortChange:
				changed = v.Changed
			}
			if changed || (setup && !reflect.DeepEqual(before, after)) || z.orcaRuntime.Revision() != rev || z.cleanup.Revision() != cleanRev {
				failure["changed"] = true
			}
			return failure
		}
	}
	if err != nil {
		switch {
		case errors.Is(err, workspace.ErrNotFound):
			return adminFailure(7, "查询工作区", workspace.ErrNotFound.Error())
		case errors.Is(err, workspace.ErrCapacity):
			return adminFailure(4, "容量检查", workspace.ErrCapacity.Error())
		case errors.Is(err, workspace.ErrState):
			return adminFailure(5, "状态检查", workspace.ErrState.Error())
		case errors.Is(err, workspace.ErrDenied), errors.Is(err, workspace.ErrStation):
			return adminFailure(3, "前置检查", err.Error())
		case errors.Is(err, errUnsupported):
			return adminFailure(6, "离线管理", errUnsupported.Error())
		default:
			return adminFailure(2, "参数校验", workspace.ErrInvalid.Error())
		}
	}
	return row{"action": "admin", "ok": true, "data": data}
}

func (z *zoneSession) applyCommand(cmd workspace.Command, raw json.RawMessage) (any, error) {
	m := z.manager
	id := cmd.ID
	if len(raw) > 0 {
		switch cmd.Name {
		case "start", "stop", "status":
			if z.legacyWorkflow {
				return nil, workspace.ErrInvalid
			}
		case "provision", "destroy", "fw-compat", "rdp-password", "set-sshkey", "clear-sshkey", "mihomo", "set-egress", "clear-egress", "test-egress",
			"setup", "agent", "repair-agents", "host-status", "host-packages", "comm-packages", "allocate", "set-contacts", "set-resources", "set-identity", "set-open-ports", "host-clean", "orca-runtime", "link", "pair-offer", "port-group", "set-port":
			// Only operations with typed payloads reach their decoders below.
		case "compute":
			offer := !z.legacyV30 && (cmd.Option == "pair-file" || cmd.Option == "revoke-pair")
			register := !z.legacyV31 && cmd.Option == "register-key"
			if !offer && !register && cmd.Option != "status" && cmd.Option != "stations" && cmd.Option != "renew" && cmd.Option != "set" && cmd.Option != "remove" {
				return nil, workspace.ErrInvalid
			}
		default:
			return nil, workspace.ErrInvalid
		}
	}
	var err error
	var update any
	switch cmd.Name {
	case "fw-compat":
		if !z.legacyV20 {
			return z.pollAndCheck(raw)
		}
		if len(raw) == 0 {
			return m.FWCompat(), nil
		}
		var fixture workspace.FWFixture
		if station.DecodeStrict(raw, &fixture) != nil {
			return nil, workspace.ErrInvalid
		}
		return m.CheckFWCompat(fixture)
	case "rdp-password":
		return m.DesktopStatus(id, raw)
	case "set-sshkey", "clear-sshkey":
		return m.FileGrantChange(id, cmd.Name == "clear-sshkey", raw)
	case "mihomo":
		if id != "" {
			var q struct {
				Verified *bool  `json:"verified,omitempty"`
				Ready    *bool  `json:"ready,omitempty"`
				ID       string `json:"id"`
			}
			if len(raw) > 0 && (station.DecodeStrict(raw, &q) != nil || q.ID != "") {
				return nil, workspace.ErrInvalid
			}
			q.ID = id
			raw, _ = json.Marshal(q)
		}
		return z.catalog.Apply(cmd.Option, raw, z.now.Unix(), m.List())
	case "set-egress", "clear-egress", "test-egress":
		return z.egress.Apply(cmd.Name, id, raw, z.now.Unix(), m, &z.catalog)
	case "link", "pair-offer":
		var q workspace.AccessFixture
		if len(raw) > 0 && station.DecodeStrict(raw, &q) != nil {
			return nil, workspace.ErrInvalid
		}
		return m.Access(id, cmd.Name == "pair-offer", q)
	case "orca-runtime":
		var q workspace.OrcaRuntimeInput
		if len(raw) > 0 && station.DecodeStrict(raw, &q) != nil {
			return nil, workspace.ErrInvalid
		}
		q.Now = z.now.Unix()
		v, err := z.orcaRuntime.Apply(cmd.Option, q, m.List())
		if z.wechat != nil && (cmd.Option != "status" || len(raw) > 0) {
			z.wechat.SetReady(z.ingressReady())
		}
		return v, err
	case "set-identity":
		return m.SetLocaleJSON(id, raw)
	case "clear-identity":
		return m.ClearLocale(id)
	case "set-open-ports":
		return m.SetOpenPortsJSON(id, raw)
	case "host-clean":
		return z.cleanup.Apply(cmd.Option, raw, m.List())
	case "open-ports-list":
		return m.OpenPortsList(), nil
	case "host-status":
		if len(raw) == 0 {
			return m.HostStatus()
		}
		var snapshot workspace.HostStatusSnapshot
		if station.DecodeStrict(raw, &snapshot) != nil {
			return nil, workspace.ErrInvalid
		}
		return workspace.SummarizeHostStatus(snapshot, m.List())
	case "host-packages":
		var fixture workspace.HostPackageRequest
		if station.DecodeStrict(raw, &fixture) != nil {
			return nil, workspace.ErrInvalid
		}
		return workspace.CheckHostPackages(fixture), nil
	case "comm-packages":
		var fixture workspace.CommPackageRequest
		if station.DecodeStrict(raw, &fixture) != nil {
			return nil, workspace.ErrInvalid
		}
		return workspace.CheckCommPackages(fixture), nil
	case "allocate":
		// A supplied pair of inventory samples stands in for two distinct
		// reads. Keep the operator's original JSON intact through both scans.
		var observed struct {
			Request   json.RawMessage          `json:"request"`
			Inventory *workspace.InventoryFlow `json:"inventory"`
		}
		if station.DecodeStrict(raw, &observed) == nil && observed.Inventory != nil && len(observed.Request) > 0 {
			return m.AllocateInventoryJSON(observed.Request, *observed.Inventory)
		}
		return m.AllocateJSON(raw)
	case "destroy":
		return z.retireObserved(id, cmd.Option == "--keep-home", raw)
	case "files-list":
		return m.FilesList(), nil
	case "files-info":
		return m.FilesInfo(id)
	case "agent", "repair-agents", "setup":
		var q workspace.SetupInput
		if len(raw) > 0 && station.DecodeStrict(raw, &q) != nil {
			return nil, workspace.ErrInvalid
		}
		switch cmd.Name {
		case "agent":
			return m.Agent(id, cmd.Option, cmd.Component, q)
		case "repair-agents":
			return m.RepairAgents(id, q)
		default:
			return m.Setup(id, q)
		}
	case "provision":
		if !z.legacyEvents {
			result, e := m.ProvisionObserved(id, raw)
			if result.Changed {
				z.refreshBindings()
			}
			return result, e
		}
		err = m.Provision(id)
	case "status":
		if !z.legacyWorkflow {
			if len(raw) > 0 {
				return m.ResourceStatus(id, raw)
			}
			view, e := m.LifecycleStatus(id)
			if e != nil {
				return nil, e
			}
			// Preserve the pre-observation projection for allocations that
			// have not started or produced any lifecycle result.
			if view.Lifecycle.Operation == "" && !view.ServiceLive && view.FailedStep == nil {
				return view.Record, nil
			}
			return view, nil
		}
	case "start", "stop":
		if !z.legacyWorkflow {
			view, e := z.observeLifecycle(id, cmd.Name, raw)
			if view.LinkUpdate != nil {
				update = view.LinkUpdate
			}
			if e != nil {
				return view, e
			}
		} else if cmd.Name == "start" {
			err = z.startManaged(id)
		} else {
			err = m.Stop(id)
		}
		if cmd.Name == "start" && err == nil {
			z.orcaRuntime.Forget(id)
		}
	case "port-group":
		move := m.MigratePortGroup
		if z.legacyV38 {
			move = m.MigratePortGroupV38
		}
		migration, e := move(raw)
		if migration.Changed {
			z.refreshBindings()
		}
		return migration, e
	case "set-port":
		if z.legacyCommands {
			err = m.SetPort(id, cmd.Port)
		} else {
			change, e := m.SetPortObserved(id, cmd.Port, raw)
			if change.LinkUpdate != nil {
				update = change.LinkUpdate
			}
			if change.Changed {
				z.refreshBindings()
			}
			if e != nil {
				return change, e
			}
		}
	case "set-resources":
		if z.legacyWorkflow {
			return m.SetResourcesJSON(id, raw)
		}
		res, _, e := m.ResizeObserved(id, raw, workspace.ResizeUnits{})
		return res, e
	case "set-component":
		err = m.SetComponentLegacy(id, cmd.Component, cmd.Option == "on")
	case "set-contacts":
		if r := z.routes[id]; r != nil {
			prev := z.zoneRoute
			z.zoneRoute = r
			defer func() { z.zoneRoute = prev }()
			return z.replaceRoster(raw)
		}
		err = m.SetContactsJSON(id, raw)
		if err == nil {
			z.rosterSynced(id)
		}
	case "wxbridge-mode", "wxbridge-status":
		rec, ok := m.Get(id)
		if !ok {
			return nil, workspace.ErrNotFound
		}
		r := z.routes[id]
		var raw []byte
		if cmd.Name == "wxbridge-status" && rec.Role == workspace.Comm && rec.State != "destroyed" && (z.homes != nil || rec.State != "running") {
			raw = z.lastHeartbeat(rec)
		} else {
			raw = z.bridgeObservation(rec)
		}
		if r == nil {
			if cmd.Name == "wxbridge-status" {
				return m.WXBridgeStatus(id, raw, z.now.Unix())
			}
			return nil, workspace.ErrDenied
		}
		if cmd.Name == "wxbridge-mode" {
			if !r.wechat.SetMode(cmd.Option, uint64(z.now.UnixMilli())) {
				return nil, workspace.ErrState
			}
			r.controlMode, r.controlSeq = cmd.Option, z.now.UnixMilli()
			raw = z.bridgeObservation(rec)
		}
		active := m.BridgeEnabled(id) && !r.yield.Blocked() && z.runtimeReady(id, r.work) && m.Authorize(id, r.work) == nil
		status, _ := m.WXBridgeStatus(id, raw, z.now.Unix())
		return row{"id": id, "mode": r.wechat.Mode(), "ready": active, "status": status}, nil
	case "orcalink":
		switch cmd.Option {
		case "add":
			err = m.EnableLink(id)
		case "remove":
			err = m.DisableLink(id)
		case "pair":
			err = m.Pair(id)
		}
	case "filelink":
		if cmd.Option == "add" && !z.legacyFileLink {
			err = m.EnableFileLink(id)
		} else {
			err = m.SetFileLink(id, workspace.Xfer{Enabled: cmd.Option != "remove", Keyed: cmd.Option == "key"})
		}
	case "compute":
		switch cmd.Option {
		case "register-key":
			if z.legacyV31 {
				return nil, errUnsupported
			}
			result, e := m.RegisterStation(id, raw, z.now)
			if e == nil && result.Paired && result.Slot > 0 {
				z.replaceStation(id, result.Slot)
			}
			return result, e
		case "pair-file":
			if z.legacyV30 {
				return nil, errUnsupported
			}
			issue := m.IssueStationOffer
			if z.legacyV33 {
				issue = m.IssueStationOfferV33
			}
			receipt, e := issue(id, raw, z.now)
			if e == nil {
				z.clearObservedOffer(id, receipt.Slot)
			}
			return receipt, e
		case "revoke-pair":
			if z.legacyV30 {
				return nil, errUnsupported
			}
			result, e := m.RevokeStationOffer(id, raw)
			if e == nil {
				result.Revoked = z.clearObservedOffer(id, result.Slot) || result.Revoked
			}
			return result, e
		case "stations":
			configure := m.ConfigureStations
			if z.legacyStationPolicy {
				configure = m.ConfigureStationsLegacy
			}
			config, e := configure(id, raw)
			if e == nil {
				for _, r := range z.routes {
					if r.work == id {
						r.stationMode = config.Mode
					}
				}
			}
			return config, e
		case "status":
			return z.stationReport(id, raw)
		case "set":
			cfg, e := m.SetComputeTiers(id, raw)
			if e == nil && z.vmEnabled {
				for _, r := range z.routes {
					if r.work != id {
						continue
					}
					for _, s := range r.slots {
						if !slices.Contains(cfg.Tiers, "native") {
							s.resetPortStream()
						}
						if s.gateway.SetLocalVMFileTiers(cfg.Tiers) != nil {
							// Never keep a station connection with stale grants.
							s.gateway.Close()
						}
					}
				}
			}
			return cfg, e
		case "renew":
			return m.RenewStation(id, raw, z.now)
		case "remove":
			remove := m.DisconnectStation
			if z.legacyV33 {
				remove = m.DisconnectStationV33
			}
			result, e := remove(id, raw)
			if e == nil {
				z.dropTelemetry(id, result.Slot)
				z.releaseStation(id, result.Slot)
			}
			return result, e
		default:
			return nil, errUnsupported
		}
	default:
		return nil, errUnsupported
	}
	if err != nil {
		return nil, err
	}
	r, ok := m.Get(id)
	if !ok {
		return nil, workspace.ErrNotFound
	}
	if cmd.Name == "start" && r.Role == workspace.Comm && m.ValidTarget(id) {
		_ = z.activate(id)
	}
	if cmd.Name != "status" && z.wechat != nil && (id == z.comm || id == z.work) {
		z.wechat.SetReady(z.ingressReady())
	}
	if update != nil {
		return struct {
			workspace.Record
			LinkUpdate any `json:"linkUpdate"`
		}{r, update}, nil
	}
	return r, nil
}

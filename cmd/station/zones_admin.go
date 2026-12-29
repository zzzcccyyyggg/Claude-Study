package main

import (
	"encoding/json"
	"errors"
	"reflect"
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

func (z *zoneSession) ingressReady() bool {
	c, ok := z.manager.Get(z.comm)
	return !z.yield.Blocked() && ok && c.Components["wxbridge"] && c.Components["desktop"] && z.manager.Authorize(z.comm, z.work) == nil
}

// The administrator channel accepts an argument vector, never a shell string.
// Its only targets are the in-process manager and the selected test pair.
func (z *zoneSession) admin(a *adminInput) row {
	cmd, err := workspace.ParseCommand(a.Argv)
	var usage *workspace.UsageError
	if errors.As(err, &usage) {
		return adminFailure(usage.Code, usage.Step, usage.Message)
	}
	var data any
	if err == nil {
		var before workspace.SetupView
		setup := cmd.Name == "setup" || cmd.Name == "agent" || cmd.Name == "repair-agents"
		if setup {
			before, _ = z.manager.SetupStatus(cmd.ID)
		}
		data, err = z.applyCommand(cmd, a.Payload)
		var se *workspace.SetupError
		if errors.As(err, &se) {
			failure := adminFailure(se.Code, se.Step, se.Message)
			after, _ := z.manager.SetupStatus(cmd.ID)
			if !reflect.DeepEqual(before, after) {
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
	if len(raw) > 0 && cmd.Name != "setup" && cmd.Name != "agent" && cmd.Name != "repair-agents" && cmd.Name != "host-status" && cmd.Name != "host-packages" && cmd.Name != "comm-packages" && cmd.Name != "allocate" && cmd.Name != "set-contacts" && cmd.Name != "set-resources" && !(cmd.Name == "compute" && cmd.Option == "stations") {
		return nil, workspace.ErrInvalid
	}
	var err error
	switch cmd.Name {
	case "host-status":
		if len(raw) == 0 {
			return m.HostInventory()
		}
		var snapshot workspace.InventorySnapshot
		if station.DecodeStrict(raw, &snapshot) != nil {
			return nil, workspace.ErrInvalid
		}
		return workspace.SummarizeInventory(snapshot, m.List())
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
		return m.AllocateJSON(raw)
	case "destroy":
		return z.retire(id, cmd.Option == "--keep-home")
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
		err = m.Provision(id)
	case "status":
	case "start":
		err = m.Start(id)
	case "stop":
		err = m.Stop(id)
	case "set-port":
		err = m.SetPort(id, cmd.Port)
	case "set-resources":
		return m.SetResourcesJSON(id, raw)
	case "set-component":
		err = m.SetComponent(id, cmd.Component, cmd.Option == "on")
	case "set-contacts":
		if r := z.routes[id]; r != nil {
			prev := z.zoneRoute
			z.zoneRoute = r
			defer func() { z.zoneRoute = prev }()
			return z.replaceRoster(raw)
		}
		err = m.SetContactsJSON(id, raw)
	case "wxbridge-mode", "wxbridge-status":
		if _, ok := m.Get(id); !ok {
			return nil, workspace.ErrNotFound
		}
		r := z.routes[id]
		if r == nil {
			if cmd.Name == "wxbridge-status" {
				return m.WXBridgeStatus(id, nil, z.now.Unix())
			}
			return nil, workspace.ErrDenied
		}
		if cmd.Name == "wxbridge-mode" && !r.wechat.SetMode(cmd.Option, uint64(z.now.UnixMilli())) {
			return nil, workspace.ErrState
		}
		rec, _ := m.Get(id)
		active := rec.Components["desktop"] && rec.Components["wxbridge"] && !r.yield.Blocked() && m.Authorize(id, r.work) == nil
		status, _ := m.WXBridgeStatus(id, z.bridgeObservation(rec), z.now.Unix())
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
		err = m.SetFileLink(id, workspace.Xfer{Enabled: cmd.Option != "remove", Keyed: cmd.Option == "key"})
	case "compute":
		switch cmd.Option {
		case "stations":
			config, e := m.ConfigureStations(id, raw)
			if e == nil {
				for _, r := range z.routes {
					if r.work == id {
						r.stationMode = config.Mode
					}
				}
			}
			return config, e
		case "status":
			return m.SelectStation(id, 0)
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
	return r, nil
}

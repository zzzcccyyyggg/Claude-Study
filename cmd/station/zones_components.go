package main

import (
	"reflect"
	"strings"
	"wscompute/workspace"
)

func (z *zoneSession) changeComponent(cmd workspace.Command, raw []byte) row {
	v, err := z.manager.ApplyComponent(cmd.ID, cmd.Component, cmd.Option == "on", raw)
	var out row
	switch e := err.(type) {
	case nil:
		out = row{"action": "admin", "ok": true, "data": row{"id": v.ID, "component": v.Component, "on": v.On, "applied": v.Applied}}
	case *workspace.SetupError:
		out = adminFailure(e.Code, e.Step, e.Message)
		if v.Written {
			out["changed"] = true
		}
	default:
		out = adminFailure(2, "参数", "组件回执无效")
	}
	if len(raw) > 0 {
		out["trace"] = v.Trace
	}
	if v.Written {
		z.refreshBindings()
	}
	return out
}

// Read only. Parsing an example does not load its policy into this host.
func (z *zoneSession) hostFeatures(q zoneInput) (row, error) {
	if z.legacyComponents || !reflect.DeepEqual(q, zoneInput{Op: "host-features", Params: q.Params}) || len(q.Params) > 1 {
		return nil, errNoTurn
	}
	text := string(z.manager.NativeLimits())
	if len(q.Params) == 1 {
		text = q.Params[0]
		if len(text) > 4096 || strings.IndexByte(text, 0) >= 0 {
			return nil, errNoTurn
		}
	}
	f := workspace.ParseHostFeatures(text)
	out := row{"action": q.Op, "data": f, "comm_description": f.Comm.Describe()}
	if s, e := f.Compute.Describe(); e == nil {
		out["compute_description"] = s
	}
	return out, nil
}

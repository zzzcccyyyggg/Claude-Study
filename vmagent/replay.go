package vmagent

import (
	"context"
	"errors"
	"wscompute/vmproto"
)

// HandleRecorded handles file transactions and existing output only. It has no
// handler capable of starting a process, installing packages, or opening URLs.
func HandleRecorded(ctx context.Context, store *DiskProjects, logs *OutputHistory, m vmproto.Msg) (vmproto.Msg, error) {
	fail := func(code, msg string) (vmproto.Msg, error) {
		return vmproto.NewMsg("error", m.ID, vmproto.ErrorBody{Code: code, Msg: msg})
	}
	var out any
	var err error
	switch m.T {
	case "sync.project":
		var q vmproto.ProjectSyncRequest
		if err = m.Decode(&q); err != nil {
			return fail("bad_request", err.Error())
		}
		out, err = store.Apply(q)
	case "exec.read":
		var q vmproto.ExecRead
		if err = m.Decode(&q); err != nil {
			return fail("bad_request", err.Error())
		}
		out, err = logs.Read(ctx, q)
	default:
		return fail("unsupported", "离线验收不处理此请求")
	}
	var specific *vmproto.Error
	switch {
	case errors.As(err, &specific):
		return fail(specific.Code, specific.Msg)
	case errors.Is(err, ErrExpired):
		return fail("sync_expired", "找不到这次同步，请重新运行 pc sync")
	case err != nil:
		return fail("sync", err.Error())
	}
	return vmproto.NewMsg("reply", m.ID, out)
}

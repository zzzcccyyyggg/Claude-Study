package vmagent

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// StationRequest adapts public pc messages to the recovered VM field layout.
// The offline adapter supplies the ID and delegates the desktop mapping to station.
func (j *LocalJobs) StationRequest(ctx context.Context, m vmproto.Msg, recorded []proto.ActiveJob) (vmproto.Msg, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(code, msg string) (vmproto.Msg, error) {
		return vmproto.NewMsg("error", m.ID, vmproto.ErrorBody{Code: code, Msg: msg})
	}
	j.guestMu.Lock()
	g := j.guest
	j.guestMu.Unlock()
	send := func(kind string, body any) (any, error) {
		native, e := vmproto.NewMsg(kind, m.ID, body)
		if e != nil {
			return nil, e
		}
		return g.dispatch(ctx, native)
	}
	var result any
	var err error
	switch m.T {
	case "jobs":
		rows := j.Summaries()
		for _, job := range recorded {
			rows = append(rows, station.JobSummary{ActiveJob: job})
		}
		return vmproto.NewMsg("reply", m.ID, station.JobsReply{Jobs: rows})
	case "toolchain":
		var q vmproto.ToolchainRequest
		if station.DecodeStrict(m.Body, &q) != nil {
			return fail("bad_request", "工具链参数无效")
		}
		if g != nil {
			result, err = send("toolchain.start", vmproto.ToolchainStart{ID: "vm-" + strings.ToLower(rand.Text()[:26]), ToolchainRequest: q})
		} else {
			result, err = j.toolchain(q)
		}
	case "exec":
		var body station.NativeCommand
		if m.Decode(&body) != nil {
			return fail("bad_request", "命令参数无效")
		}
		q, invalid := body.Start("vm-" + strings.ToLower(rand.Text()[:26]))
		if invalid != nil {
			return fail("bad_request", "命令参数无效")
		}
		if g != nil {
			result, err = send("exec.start", q)
		} else {
			result, err = j.execStart(q)
		}
	case "wait", "cancel":
		var q struct {
			ID string `json:"id"`
		}
		if m.Decode(&q) != nil || q.ID == "" {
			return fail("bad_request", "缺少任务编号")
		}
		if m.T == "cancel" {
			signal := vmproto.ExecSignal{ID: q.ID, Signal: "term"}
			if g != nil {
				result, err = send("exec.signal", signal)
			} else {
				result, err = j.execSignal(signal)
			}
			if job, ok := result.(proto.ActiveJob); ok && err == nil {
				result = j.nativeSummary(job)
			}
		} else {
			for _, job := range j.List(false) {
				if job.ID == q.ID {
					return vmproto.NewMsg("reply", m.ID, j.nativeSummary(job))
				}
			}
			return fail("not_found", "no such command")
		}
	case "sync.project", "exec.read":
		if g == nil {
			return HandleRecorded(ctx, j.store, j.history, m)
		}
		result, err = g.dispatch(ctx, m)
	default:
		return fail("unsupported", "离线验收不处理此请求")
	}
	var e *vmproto.Error
	if errors.As(err, &e) {
		return fail(e.Code, e.Msg)
	}
	if err != nil {
		return fail("internal", err.Error())
	}
	return vmproto.NewMsg("reply", m.ID, result)
}

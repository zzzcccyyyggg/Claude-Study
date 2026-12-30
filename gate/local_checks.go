package gate

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// EnableLocalChecks is a host-side opt-in before AttachLocal. It does not
// change any policy tier, mark a stream connected, or grant vm-exec.
func (r *Replay) EnableLocalChecks() {
	if r.peer != nil || r.control != nil || !r.State.Paired ||
		!slices.Contains(r.State.Caps, "vm-files") || !slices.Contains(r.State.Caps, "vm-project-sync") ||
		!slices.Contains(r.State.Caps, "workspace-region") || !slices.Contains(r.State.Caps, "stream") ||
		slices.Contains(r.State.Caps, "vm-exec") {
		return
	}
	r.localChecks = true
	if !slices.Contains(r.State.Caps, station.LocalChecksCap) {
		r.State.Caps = append(slices.Clone(r.State.Caps), station.LocalChecksCap)
	}
}

func (r *Replay) localCheckChannel(st proto.PcStatus) bool {
	return r.localChecks && r.control == nil && r.peer != nil && r.State.Paired &&
		st.StreamSupported && st.VMFilesSupported && st.VMSyncSupported && !st.VMExecSupported &&
		slices.Contains(r.peer.sess.Caps, station.LocalChecksCap)
}

// Reject duplicate or case-folded aliases before forwarding. An environment
// field is not part of this protocol, even when its value would be empty.
func localCheckBody(body json.RawMessage, dest any, fields ...string) bool {
	if len(body) > 32<<10 || station.DecodeStrict(body, dest) != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if _, err := d.Token(); err != nil {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] || !slices.Contains(fields, key) {
			return false
		}
		seen[key] = true
		var value json.RawMessage
		if d.Decode(&value) != nil || string(value) == "null" {
			return false
		}
		if key == "argv" {
			var args []*string
			if json.Unmarshal(value, &args) != nil || slices.Contains(args, nil) {
				return false
			}
		}
	}
	return true
}

func (r *Replay) forwardLocalCheck(ctx context.Context, st proto.PcStatus, m proto.Msg) (proto.Msg, error) {
	fail := func(code, detail string) (proto.Msg, error) {
		return proto.NewMsg("error", m.ID, proto.ErrorBody{Code: code, Msg: detail})
	}
	if !r.localCheckChannel(st) || !st.Online || st.Paused ||
		!slices.Contains(st.Effective, "task") || !slices.Contains(st.Effective, "native") {
		return fail("disabled", "当前不允许离线检查")
	}
	if st.VMState != "running" {
		return fail("vm_off", "虚拟机尚未就绪")
	}
	if m.ID == 0 {
		return fail("bad_request", "离线检查请求编号无效")
	}
	switch m.T {
	case "exec":
		var c station.NativeCommand
		if !localCheckBody(m.Body, &c, "project", "argv", "timeoutSec", "bg") || !station.ValidLocalCheck(c) {
			return fail("bad_request", "离线检查参数无效")
		}
	case "wait", "cancel":
		var q station.TaskAction
		if !localCheckBody(m.Body, &q, "id") || !localReceiptID(q.ID) {
			return fail("bad_request", "离线检查编号无效")
		}
	case "exec.read":
		var q vmproto.ExecRead
		if !localCheckBody(m.Body, &q, "id", "offset", "max", "waitMs") || !localReceiptID(q.ID) || q.Validate() != nil {
			return fail("bad_request", "输出参数无效")
		}
	default:
		return fail("disabled", "不支持的离线检查")
	}
	return r.peer.forwardContext(ctx, m)
}

package gate

import (
	"context"
	"errors"
	"net"
	"slices"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

// Replay joins the recovered message handlers for offline client verification.
// In the product, the station keeps the job list and handles sync requests.
type Replay struct {
	State              Snapshot
	Jobs               []proto.ActiveJob
	window             requestWindow
	store              vmagent.MemoryProjects
	peer               *Gate
	control            *control
	transfers          transfers
	localToolReceipts  bool
	localScripts       bool
	localChecks        bool
	localCapacity      []string
	localStatusChanged chan struct{}
}

// AttachLocal is explicit test wiring. A station fixture stands in for the
// missing desktop application on an anonymous socket inside a disposable VM.
func (r *Replay) AttachLocal(c net.Conn) error {
	defer func() {
		if r.peer == nil {
			c.Close()
		}
	}()
	caps := r.State.Caps
	if r.control == nil && r.State.Paired && slices.Contains(caps, "workspace-region") &&
		!slices.Contains(caps, "vm-exec") && !slices.Contains(caps, LocalPreferenceCapability) {
		caps = append(slices.Clone(caps), LocalPreferenceCapability)
	}
	n, err := proto.Handshake(c, proto.Hello{Role: "gate", Min: 1, Max: 1, Caps: caps}, 5*time.Second)
	if err != nil {
		return err
	}
	if n.Peer.Role != "station" {
		return errors.New("unexpected fixture role")
	}
	s := proto.NewSession(c, n, 0, 0)
	if err = c.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		s.Close()
		return err
	}
	m, err := s.Recv()
	if err != nil {
		s.Close()
		return err
	}
	var st proto.StationStatus
	if m.T != "station.status" || m.Decode(&st) != nil {
		s.Close()
		return errors.New("missing station status")
	}
	if err = c.SetReadDeadline(time.Time{}); err != nil {
		s.Close()
		return err
	}
	st.Tiers = clean(st.Tiers)
	st.Workload = cleanWorkload(st.Workload)
	if slices.Contains(n.Caps, LocalPreferenceCapability) {
		r.localCapacity = slices.Clone(st.Tiers)
	}
	r.peer = &Gate{sess: s, status: &st, since: time.Now()}
	r.localStatusChanged = make(chan struct{}, 1)
	go r.peer.stationLoopNotify(r.localStatusChanged)
	return nil
}

// PublishLocalRegion keeps existing fixed-queue grants. It never adds
// a capability or a native tier.
func (r *Replay) PublishLocalRegion(region proto.WorkspaceRegion) error {
	if r.peer == nil || !r.State.Paired || !region.Valid() || !slices.Contains(r.peer.sess.Caps, "workspace-region") || !slices.Contains(intersect(r.State.Policy.Server, r.State.Policy.Set), "task") {
		return errors.New("local region policy unavailable")
	}
	tiers := []string{"task"}
	if r.localScriptChannel() && slices.Contains(r.localServerSelection(r.status()), "script") {
		tiers = append(tiers, "script")
	}
	msg, e := proto.NewMsg("policy", 0, proto.Policy{Allowed: tiers, Region: &region})
	if e != nil {
		return e
	}
	if e = r.peer.sess.Send(msg); e != nil {
		return e
	}
	r.CloseLocalPortStream()
	return nil
}

func (r *Replay) Close() {
	if r.peer != nil {
		r.peer.sess.Close()
		r.CloseLocalPortStream()
	}
}

// LocalStatus reads the latest observations from this in-process station.
// Status reads do not consume the fixed-task request budget.
func (r *Replay) LocalStatus() proto.PcStatus { return r.status() }

func (r *Replay) status() proto.PcStatus {
	if r.peer == nil {
		snap := r.State
		if r.control != nil {
			snap.StreamActive = r.control.active()
		}
		return snap.Status()
	}
	select {
	case <-r.peer.sess.Done():
		return proto.PcStatus{Online: false, Reason: "算力站连接已关闭"}
	default:
	}
	// Do not hold the station lock while reading the external policy.
	active := r.control != nil && r.control.active()
	path := r.peer.cfg.PolicyPath
	var policy PolicyFile
	if path != "" {
		policy = readPolicy(path)
	}
	r.peer.mu.Lock()
	snap := r.State
	if r.control != nil {
		snap.StreamActive = active
	}
	if path != "" {
		snap.Policy = policy
	}
	snap.Station = r.peer.status
	if r.peer.lastXfer != nil {
		snap.LastXfer = r.peer.lastXfer
	}
	snap.Caps = r.peer.sess.Caps
	if snap.Since.IsZero() {
		snap.Since = r.peer.since
	}
	if snap.RTT == 0 {
		snap.RTT = r.peer.sess.RTT()
	}
	if r.peer.stream != nil && r.peer.stream.ctx.Err() != nil {
		snap.StreamActive = false
	}
	st := snap.Status()
	if r.peer.localPortLocked() != nil {
		if !localPortPermitted(st) || r.peer.stream.ctx.Err() != nil {
			r.peer.revokeStreamLocked()
			st.StreamConnected = false
		} else {
			st.StreamConnected = true
		}
	}
	r.peer.mu.Unlock()
	if r.localToolChannel(st) {
		st.VMToolchainSupported = true
	}
	return st
}

func (r *Replay) Handle(m proto.Msg) (proto.Msg, error) {
	if !r.window.allow() {
		return tooManyRequests(m)
	}
	return r.dispatch(context.Background(), m)
}

func tooManyRequests(m proto.Msg) (proto.Msg, error) {
	return proto.NewMsg("error", m.ID, proto.ErrorBody{Code: "busy", Msg: "每秒请求过多，请稍后再试"})
}

// dispatch is called only after spending one request in the shared window.
func (r *Replay) dispatch(ctx context.Context, m proto.Msg) (proto.Msg, error) {
	fail := func(code, msg string) (proto.Msg, error) {
		return proto.NewMsg("error", m.ID, proto.ErrorBody{Code: code, Msg: msg})
	}
	reply := func(data any) (proto.Msg, error) { return proto.NewMsg("reply", m.ID, data) }
	if m.T == "status" && r.peer != nil {
		r.peer.sess.Probe()
	}
	st := r.status()
	if m.T == "status" {
		return reply(st)
	}
	st = r.control.ready(st)
	switch m.T {
	case "ls", "du", "mv", "rm", "get", "put":
		if r.peer == nil || !r.State.Paired || !folderAllowed(st) {
			return fail("disabled", "算力站文件夹不可用")
		}
		return r.forwardFolder(ctx, m)
	case "jobs":
		if r.peer != nil {
			return r.peer.forwardContext(ctx, m)
		}
		rows := r.Jobs
		if rows == nil {
			rows = []proto.ActiveJob{}
		}
		return reply(map[string]any{"jobs": rows})
	case "port":
		return r.port(ctx, m, st)
	case "vm.ensure", "vm.stop":
		if r.peer == nil || !r.State.Paired || !slices.Contains(st.Effective, "native") {
			return fail("disabled", "当前不允许虚拟机操作")
		}
		var body map[string]any
		if m.Decode(&body) != nil || body == nil || len(body) != 0 {
			return fail("badrequest", "虚拟机操作参数无效")
		}
		resp, err := r.peer.forwardContext(ctx, m)
		if err == nil && m.T == "vm.stop" && resp.T == "reply" {
			r.control.resetPorts(ctx)
			r.CloseLocalPortStream()
		}
		return resp, err
	case "vm.files.put", "vm.files.get", "vm.files.cancel":
		if r.peer == nil || !st.VMFilesSupported || !slices.Contains(st.Effective, "native") {
			return fail("disabled", "当前不允许虚拟机文件复制")
		}
		if _, err := station.DecodeFileRequest(m.T, m.Body); err != nil {
			return fail("badrequest", err.Error())
		}
		if m.T != "vm.files.cancel" && st.VMState != "running" {
			return fail("vm_off", "虚拟机尚未就绪")
		}
		return r.peer.forwardContext(ctx, m)
	case "run", "script", "exec", "wait", "cancel":
		if station.UsesFixedQueue(m) {
			taskOK := slices.Contains(st.Effective, "task") && m.T != "script"
			scriptOK := slices.Contains(st.Effective, "script") && m.T != "run"
			if r.peer == nil || !r.State.Paired || !(taskOK || scriptOK) {
				return fail("disabled", "当前不允许这类任务")
			}
			return r.peer.forwardContext(ctx, m)
		}
		if r.localChecks {
			return r.forwardLocalCheck(ctx, st, m)
		}
		if r.peer == nil || !st.VMExecSupported || !slices.Contains(st.Effective, "native") {
			return fail("disabled", "当前不允许虚拟机命令")
		}
		if m.T == "exec" && (st.VMState != "running" || st.StreamSupported && !st.StreamConnected) {
			return fail("offline", "虚拟机流连接尚未就绪")
		}
		return r.peer.forwardContext(ctx, m)
	case "toolchain", "vm.desktop.open":
		if r.peer == nil || !slices.Contains(st.Effective, "native") || m.T == "toolchain" && !st.VMToolchainSupported || m.T == "vm.desktop.open" && !st.VMDesktopOpenSupported {
			return fail("disabled", "当前没有此虚拟机能力")
		}
		if st.VMState != "running" {
			return fail("vm_off", "虚拟机尚未就绪")
		}
		if m.T == "toolchain" {
			local := r.localToolChannel(st)
			if local && !slices.Contains(st.Effective, "task") {
				return fail("disabled", "当前不允许离线工具链")
			}
			var q vmproto.ToolchainRequest
			if station.DecodeStrict(m.Body, &q) != nil || local && q.ValidateClient() != nil || !local && q.Validate() != nil {
				return fail("bad_request", "虚拟机工具链版本、校验值或系统包参数不匹配")
			}
			if (q.Op == "add" || q.Op == "apt") && !st.StreamConnected && !local {
				return fail("offline", "虚拟机流连接尚未就绪")
			}
		} else {
			var q vmproto.DesktopOpen
			if station.DecodeStrict(m.Body, &q) != nil || q.Validate() != nil {
				return fail("bad_request", "只允许虚拟机回环网址")
			}
		}
		return r.peer.forwardContext(ctx, m)
	case "exec.read":
		if r.localChecks && (r.localCheckChannel(st) || !r.localToolChannel(st)) {
			return r.forwardLocalCheck(ctx, st, m)
		}
		local := r.localToolChannel(st) && slices.Contains(st.Effective, "task") && st.VMState == "running"
		if r.peer == nil || !slices.Contains(st.Effective, "native") || !(st.VMExecSupported || local) {
			return fail("denied", "没有可读取的虚拟机任务")
		}
		var read vmproto.ExecRead
		if m.Decode(&read) != nil || read.Validate() != nil || local && !localReceiptID(read.ID) {
			return fail("bad_request", "输出参数无效")
		}
		return r.peer.forwardContext(ctx, m)
	case "sync.put":
		if r.peer != nil && st.VMState != "running" {
			return fail("vm_off", "虚拟机尚未就绪")
		}
		return r.forwardXfer(ctx, m, st)
	case "sync.project":
		if r.peer != nil && st.VMState != "running" {
			return fail("vm_off", "虚拟机尚未就绪")
		}
		if !slices.Contains(st.Effective, "native") || !st.VMSyncSupported {
			return fail("denied", "当前不允许项目同步")
		}
		var q vmproto.ProjectSyncRequest
		if err := m.Decode(&q); err != nil {
			return fail("bad_request", err.Error())
		}
		if err := q.Validate(); err != nil {
			return fail("bad_request", err.Error())
		}
		if q.Op == "abort" || q.Op == "commit" {
			r.transfers.release(q.ID, q.Project)
		}
		if r.peer != nil {
			return r.peer.forwardContext(ctx, m)
		}
		res, err := r.store.Apply(q)
		if errors.Is(err, vmagent.ErrExpired) {
			return fail("sync_expired", err.Error())
		}
		if err != nil {
			return fail("sync", err.Error())
		}
		return reply(res)
	default:
		return fail("unsupported", "离线验收不处理此请求")
	}
}

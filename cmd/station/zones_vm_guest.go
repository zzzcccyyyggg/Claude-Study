package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"wscompute/mux"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

// A disposable guest lives as long as its explicitly enabled local station.
// Power cycling replaces its setup session but keeps the same private disk.
// The only two endpoints are the control connection and mux file streams.
type zoneVMGuest struct {
	area          *vmagent.FileArea
	disk          *vmagent.DiskProjects
	jobs          *vmagent.LocalJobs
	guest         *vmagent.GuestSession
	power         *station.Power
	region        proto.WorkspaceRegion
	grants        grants
	policyApplied chan<- struct{}

	mu     sync.Mutex
	copies map[uint32]context.CancelFunc
}

func zoneVMFileCapabilities() []string {
	return []string{"stream", "workspace-region", "vm-project-sync", "vm-toolchain", "vm-files", "vm-port"}
}

func openZoneVMGuest() (*nativeLink, func(), error) {
	root, err := os.MkdirTemp("", "zones-guest-")
	if err != nil {
		return nil, nil, err
	}
	disk, err := vmagent.OpenDiskProjects(filepath.Join(root, "disk"))
	if err != nil {
		os.RemoveAll(root)
		return nil, nil, err
	}
	area, err := vmagent.OpenFileArea(disk, 64<<20)
	if err != nil {
		disk.Close()
		os.RemoveAll(root)
		return nil, nil, err
	}
	history, err := vmagent.NewOutputHistory(root)
	if err != nil {
		area.Close()
		disk.Close()
		os.RemoveAll(root)
		return nil, nil, err
	}
	jobs := vmagent.NewLocalJobs(disk, history)
	closeDisk := func() {
		jobs.Close()
		history.Close()
		area.Close()
		disk.Close()
		os.RemoveAll(root)
	}
	// Same synthetic receipts as the offline operator panel. A power cycle
	// replaces the session only, so removing a receipt survives a restart.
	if err = jobs.SeedToolReceipts([]string{"go@1.26"}, []string{"jq"}); err != nil {
		closeDisk()
		return nil, nil, err
	}
	profile := station.DesktopProfile{
		Host:   station.HostFacts{CPUCount: 4, MemoryMB: 8192, FreeBytes: 32 << 30, HasDisk: true},
		Region: proto.WorkspaceRegion{Timezone: "UTC", Locale: "C.UTF-8"},
	}
	initial := proto.StationStatus{VMState: "off", Tiers: []string{"native"}, Workload: &proto.Workload{MaxJobs: 4, CPUPercent: 50, MemoryMB: 2048}}
	g := &zoneVMGuest{area: area, disk: disk, jobs: jobs, region: profile.Region, grants: grants{native: true},
		power: station.NewPower(profile, initial, time.Now()), copies: make(map[uint32]context.CancelFunc)}

	applied := make(chan struct{})
	g.policyApplied = applied
	left, right := net.Pipe()
	local := mux.New(left, mux.Config{Initiator: true, WriteTimeout: 30 * time.Second})
	remote := mux.New(right, mux.Config{WriteTimeout: 30 * time.Second})
	control := local.ControlConn()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer remote.Close()
		g.serve(remote)
	}()
	link, err := connectNative(control)
	// Always break both transports before waiting. A half-uploaded file
	// may be blocked waiting for its trailer, with no future control reply.
	cleanup := sync.OnceFunc(func() {
		if link != nil {
			link.session.Close()
		}
		control.Close()
		local.Close()
		remote.Close()
		<-done
		closeDisk()
	})
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	link.streams = local
	link.policyApplied = applied
	return link, cleanup, nil
}

func (g *zoneVMGuest) serve(ms *mux.Session) {
	control := ms.ControlConn()
	defer control.Close()
	hello := proto.Hello{Role: "station", Min: 1, Max: 1, Caps: zoneVMFileCapabilities()}
	n, err := proto.Handshake(control, hello, 5*time.Second)
	if err != nil || n.Peer.Role != "gate" {
		return
	}
	sess := proto.NewSession(control, n, 5*time.Second, 40*time.Second)
	defer sess.Close()
	if g.publish(sess, "off") != nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); g.accept(ctx, ms, &wg) }()
	defer func() {
		cancel()
		ms.Close()
		wg.Wait()
	}()
	for {
		m, e := sess.Recv()
		if e != nil || g.handle(ctx, sess, m) != nil {
			return
		}
		if (m.T == "policy" || m.T == ownerGuestPause) && g.policyApplied != nil {
			select {
			case g.policyApplied <- struct{}{}:
			case <-ms.Done():
				return
			}
		}
	}
}

func (g *zoneVMGuest) publish(s *proto.Session, state string) error {
	m, err := proto.NewMsg("station.status", 0, proto.StationStatus{
		Version: "offline-zone-guest", VMState: state, Tiers: []string{"native"},
	})
	if err != nil {
		return err
	}
	return s.Send(m)
}

// Only the adapter constructs setup and shutdown operations. Project
// sync is admitted separately and never forwarded as a job.
func (g *zoneVMGuest) configure(ctx context.Context, state string) error {
	if state == "off" && g.guest != nil {
		_, err := g.guest.Handle(ctx, vmproto.Msg{T: "shutdown"})
		g.guest.Close()
		g.guest = nil
		return err
	}
	if state != "running" {
		return nil
	}
	if g.guest == nil {
		g.guest = g.jobs.AttachGuest()
	}
	v := g.power.View(station.GuestActivity{})
	setup := vmproto.Setup{UnixMs: time.Now().UnixMilli(), TZ: g.region.Timezone, Lang: g.region.Locale,
		CPUs: v.CPUs, MemMB: v.RunningMemoryMB}
	for _, step := range []struct {
		kind string
		body any
	}{
		{"setup", setup}, {"disk.limit", vmproto.DiskLimit{GB: v.DiskGB}},
	} {
		m, e := vmproto.NewMsg(step.kind, 0, step.body)
		if e != nil {
			return e
		}
		if _, e = g.guest.Handle(ctx, m); e != nil {
			return e
		}
	}
	return nil
}

func (g *zoneVMGuest) handle(ctx context.Context, s *proto.Session, m proto.Msg) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	var states []string
	var err error
	var result any = struct{}{}
	ownerStop := m.T == ownerGuestPause
	if ownerStop {
		if g.policyApplied == nil || m.ID != 0 {
			return errors.New("unexpected owner event")
		}
		m.T = "policy"
	}
	switch m.T {
	case "policy":
		next := g.grants
		p, e := next.apply(m)
		if e != nil {
			return e
		}
		if ownerStop && (next.native || p.Region != nil) {
			return errors.New("invalid owner pause")
		}
		if !next.native {
			g.grants = next
			g.jobs.SetNativeAllowed(false)
			for _, cancel := range g.copies {
				cancel()
			}
			// Discard an incomplete project on revocation. A future grant
			// cannot use a previous transaction ID to finish the commit.
			if g.guest != nil {
				g.guest.Close()
				g.guest = nil
			}
			if ownerStop {
				states, err = g.power.StopContext(ctx, station.GuestActivity{})
			}
		}
		if p.Region != nil && !vmagent.ValidGuestRegion(*p.Region) {
			return nil
		}
		g.grants = next
		if next.native {
			g.jobs.SetNativeAllowed(true)
		}
		if p.Region != nil && *p.Region != g.region {
			states, err = g.power.SetRegionContext(ctx, time.Now(), *p.Region)
			if err != nil {
				return err
			}
			g.region = *p.Region
		}
		if next.native && g.guest == nil && g.power.State() == "running" && len(states) == 0 {
			return g.configure(ctx, "running")
		}
	case "vm.ensure", "vm.stop":
		if !g.grants.native {
			return sendFailure(s, m.ID, "disabled", "虚拟机文件功能未启用")
		}
		if m.ID == 0 || len(m.Body) > 0 && station.DecodeStrict(m.Body, &struct{}{}) != nil {
			return sendFailure(s, m.ID, "badrequest", "开关机请求无效")
		}
		if m.T == "vm.ensure" {
			states, err = g.power.EnsureContext(ctx, time.Now())
		} else {
			if g.disk.SyncActive() {
				return sendFailure(s, m.ID, "busy", "项目同步尚未结束")
			}
			states, err = g.power.StopContext(ctx, station.GuestActivity{Copies: len(g.copies), Jobs: len(g.jobs.List(true))})
		}
	case "exec", "wait", "cancel":
		if !g.grants.native || !g.checkRequest(m) {
			return sendFailure(s, m.ID, "disabled", "此操作不属于本机离线验收")
		}
		if g.guest == nil || g.power.State() != "running" {
			return sendFailure(s, m.ID, "vm_off", "虚拟机尚未就绪")
		}
		reply, e := g.jobs.StationRequest(ctx, vmproto.Msg(m), nil)
		if e != nil {
			return sendFailure(s, m.ID, "internal", "离线任务回执不可用")
		}
		return s.Send(proto.Msg(reply))
	case "toolchain", "exec.read":
		if !g.grants.native {
			return sendFailure(s, m.ID, "disabled", "当前不允许查询离线工具链")
		}
		if g.guest == nil || g.power.State() != "running" {
			return sendFailure(s, m.ID, "vm_off", "虚拟机尚未就绪")
		}
		if m.ID == 0 {
			return sendFailure(s, m.ID, "bad_request", "工具链请求编号无效")
		}
		if m.T == "toolchain" {
			var q vmproto.ToolchainRequest
			// The station accepts the PC catalog. The older guest then
			// independently checks its own pins in toolchain.start.
			if station.DecodeStrict(m.Body, &q) != nil || q.ValidateClient() != nil {
				return sendFailure(s, m.ID, "bad_request", "工具链参数无效")
			}
		} else {
			var q vmproto.ExecRead
			if station.DecodeStrict(m.Body, &q) != nil || q.Validate() != nil {
				return sendFailure(s, m.ID, "bad_request", "工具链输出参数无效")
			}
			if !g.hasToolReceipt(q.ID) && !g.hasCheck(q.ID) {
				return sendFailure(s, m.ID, "not_found", "没有这个工具链回执")
			}
		}
		// The two kinds of output share the original offset protocol.
		// Only IDs issued by this disposable guest are eligible.
		reply, e := g.jobs.StationRequest(ctx, vmproto.Msg(m), nil)
		if e != nil {
			return sendFailure(s, m.ID, "internal", "离线工具链回执不可用")
		}
		return s.Send(proto.Msg(reply))
	case "sync.project":
		if !g.grants.native {
			return sendFailure(s, m.ID, "disabled", "当前不允许项目同步")
		}
		if g.guest == nil || g.power.State() != "running" {
			return sendFailure(s, m.ID, "vm_off", "虚拟机尚未就绪")
		}
		var q vmproto.ProjectSyncRequest
		if m.ID == 0 || station.DecodeStrict(m.Body, &q) != nil || q.Validate() != nil || !station.ValidSharedName(q.Project) {
			return sendFailure(s, m.ID, "bad_request", "项目同步请求无效")
		}
		// These projects share the temporary disk used by vm.files.
		// Accept only ordinary portable paths that round-trip via that API.
		for _, e := range q.Entries {
			guest := "/home/dev/项目/" + q.Project + "/" + e.Path
			_, valid := station.GuestFilePath(guest, true)
			if name, e2 := station.CleanRel(e.Path); e2 != nil || name != e.Path || !valid || e.Kind == "link" {
				return sendFailure(s, m.ID, "bad_request", "项目路径无效")
			}
		}
		if len(g.copies) > 0 && (q.Op == "plan" || q.Op == "commit") {
			return sendFailure(s, m.ID, "busy", "文件传输尚未结束")
		}
		result, err = g.guest.Handle(ctx, vmproto.Msg{T: "sync.project", ID: m.ID, Body: m.Body})
		if err != nil {
			var fault *vmproto.Error
			if errors.As(err, &fault) {
				return sendFailure(s, m.ID, fault.Code, fault.Msg)
			}
			return sendFailure(s, m.ID, "sync", "项目同步失败")
		}
	case "jobs":
		// Only nativeLink.pump's fixed jobs are public. Tool receipts are
		// private and can only be read by their returned job ID.
		result = map[string][]proto.ActiveJob{"jobs": {}}
	default:
		return sendFailure(s, m.ID, "disabled", "离线客机不支持此操作")
	}
	if err != nil {
		var power *station.PowerError
		if errors.As(err, &power) {
			return sendFailure(s, m.ID, power.Code, power.Message)
		}
		return err
	}
	for _, state := range states {
		if err = g.configure(ctx, state); err != nil {
			return err
		}
		if err = g.publish(s, state); err != nil {
			return err
		}
	}
	if m.T == "policy" {
		return nil
	}
	reply, err := proto.NewMsg("reply", m.ID, result)
	if err != nil {
		return err
	}
	return s.Send(reply)
}

func (g *zoneVMGuest) hasCheck(id string) bool {
	if !pcToolID(id) {
		return false
	}
	for _, job := range g.jobs.List(false) {
		if job.ID == id && job.Task == pcExecTask {
			return true
		}
	}
	return false
}

func (g *zoneVMGuest) checkRequest(m proto.Msg) bool {
	if m.ID == 0 {
		return false
	}
	if m.T == "exec" {
		var cmd station.NativeCommand
		return station.DecodeStrict(m.Body, &cmd) == nil && station.ValidLocalCheck(cmd)
	}
	var action station.TaskAction
	return (m.T == "wait" || m.T == "cancel") && station.DecodeStrict(m.Body, &action) == nil && g.hasCheck(action.ID)
}

func (g *zoneVMGuest) hasToolReceipt(id string) bool {
	for _, job := range g.jobs.List(false) {
		if job.ID == id && job.Task == "虚拟机工具链" && (job.State == "done" || job.State == "failed") {
			return true
		}
	}
	return false
}

// A caller can issue stop as soon as it reads the final FIN or refusal.
// Release the copy lease before that notification becomes visible. The
// worker still belongs to the shutdown wait group until all handles close.
type zoneVMFileStream struct {
	*mux.Stream
	release func()
}

func (s zoneVMFileStream) CloseWrite() error {
	s.release()
	return s.Stream.CloseWrite()
}

func (s zoneVMFileStream) Refuse(reason string) error {
	s.release()
	return s.Stream.Refuse(reason)
}

func (g *zoneVMGuest) accept(parent context.Context, ms *mux.Session, wg *sync.WaitGroup) {
	for {
		stream, err := ms.Accept(parent)
		if err != nil {
			return
		}
		g.mu.Lock()
		if !g.grants.native || g.power.State() != "running" || g.guest == nil || len(g.copies) >= 16 {
			g.mu.Unlock()
			stream.Refuse("file transfer unavailable")
			continue
		}
		ctx, cancel := context.WithCancel(parent)
		g.copies[stream.ID()] = cancel
		g.power.Touch(time.Now())
		g.mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			release := sync.OnceFunc(func() {
				g.mu.Lock()
				delete(g.copies, stream.ID())
				g.power.Touch(time.Now())
				g.mu.Unlock()
			})
			stop := context.AfterFunc(ctx, func() { release(); stream.Close() })
			_ = g.area.ServeGuestFile(ctx, stream.Target(), zoneVMFileStream{stream, release})
			stop()
			release()
			stream.Close()
			cancel()
		}()
	}
}

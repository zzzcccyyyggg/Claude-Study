// Offline station process. The only control channel is the caller's two
// anonymous pipe pairs. No network transport, resident service or real identity.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"time"
	"wscompute/mux"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

func serve(conn net.Conn, folder *vmagent.FolderService, guest *nativeLink) error {
	return serveObserved(conn, folder, guest, nil)
}

// Count and list from one visible queue snapshot. A worker may finish
// one job and start the next immediately after List releases its lock.
func fixedJobSnapshot(list func(bool) []proto.ActiveJob) (queued int, live []proto.ActiveJob) {
	live = []proto.ActiveJob{}
	for _, v := range list(false) {
		switch v.State {
		case "queued":
			queued++
		case "running", "cancelling":
			live = append(live, v)
		}
	}
	return queued, live
}

// The in-memory fixture can observe receipt after the same policy parser
// and authority update used by the desktop. No extra wire message is sent.
func serveObserved(conn net.Conn, folder *vmagent.FolderService, guest *nativeLink, observed chan<- proto.WorkspaceRegion) error {
	var caps []string
	if observed != nil {
		caps = []string{"workspace-region"}
	}
	if guest != nil {
		caps = guest.session.Caps
		if observed != nil && guest.policyApplied != nil {
			caps = append(slices.Clone(caps), station.LiteralScriptCap, station.LocalChecksCap)
		}
	}
	if observed != nil && (guest == nil || guest.policyApplied != nil) && !slices.Contains(caps, "vm-exec") {
		caps = append(slices.Clone(caps), ownerSettingsCapability)
	}
	n, err := proto.Handshake(conn, proto.Hello{Role: "station", Min: 1, Max: 1, Caps: caps}, 30*time.Second)
	if err != nil {
		return err
	}
	if n.Peer.Role != "gate" {
		return errors.New("unexpected peer")
	}
	sess := proto.NewSession(conn, n, 5*time.Second, 40*time.Second)
	defer sess.Close()
	jobs := vmagent.NewFixedJobs(folder, 4)
	if guest != nil && guest.fixture != nil {
		guest.fixture.bindQueue(jobs)
	}
	scripts := slices.Contains(n.Caps, station.LiteralScriptCap)
	if scripts {
		jobs.SetPermissions(true, false)
	}
	var serial sync.Mutex
	var owner *station.Settings
	localOwner := observed != nil && slices.Contains(n.Caps, ownerSettingsCapability) && slices.Contains(n.Caps, "workspace-region") && !slices.Contains(n.Caps, "vm-exec")
	publish := func() error {
		serial.Lock()
		defer serial.Unlock()
		queued, live := fixedJobSnapshot(jobs.List)
		st := proto.StationStatus{Version: "offline-station", Tiers: []string{"task"}, VMState: "off", Queue: queued,
			UsedMB: (folder.AddedBytes() + (1 << 20) - 1) >> 20, LimitMB: 4096,
			Workload: &proto.Workload{MaxJobs: 4, CPUPercent: 50, MemoryMB: 2048, Running: live}}
		if scripts {
			st.Tiers = append(st.Tiers, "script")
		}
		if guest != nil {
			guest.overlay(&st)
		}
		projectOwnerStatus(owner, &st)
		m, e := proto.NewMsg("station.status", 0, st)
		if e != nil {
			return e
		}
		return sess.Send(m)
	}
	if err = publish(); err != nil {
		jobs.Close()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	allowed := grants{task: true, native: guest != nil, scriptCap: scripts}
	server := allowed
	guestChanged := make(chan struct{}, 1)
	authority := fileAuthority{session: ctx, nativeReady: guest != nil && guest.available()}
	authority.setPolicy(allowed)
	files := make(chan folderRequest, 16)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		sess.Close()
		// A guest disconnect also releases its reservation. Freeze the
		// queue before closing that stream during station shutdown.
		jobs.Close()
		if guest != nil {
			guest.session.Close()
		}
		wg.Wait()
	}()
	if guest != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			notifyGuest := func() error {
				authority.setNative(guest.available())
				select {
				case guestChanged <- struct{}{}:
				default:
				}
				return publish()
			}
			if guest.pump(sess, notifyGuest, jobs.Summaries) != nil {
				sess.Close()
			}
		}()
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-jobs.Changes():
				if publish() != nil {
					sess.Close()
					return
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case q := <-files:
				reply, e := folder.HandleWithProgress(q.ctx, q.msg, sess.Send)
				// The updated quota must reach the gate before the commit response.
				if e != nil || folderChanged(q.msg, reply) && publish() != nil || sess.Send(reply) != nil {
					sess.Close()
					return
				}
			}
		}
	}()
	for {
		m, e := sess.Recv()
		if errors.Is(e, io.EOF) || errors.Is(e, net.ErrClosed) {
			return nil
		}
		if e != nil {
			return e
		}
		changeOwner := m.T == ownerSettingsMessage && localOwner
		if m.T == "policy" || changeOwner {
			var p proto.Policy
			if changeOwner {
				cfg, err := station.ParsePreferences(m.Body, station.HostFacts{CPUCount: 8, MemoryMB: 4096}, nil)
				if m.ID == 0 || err != nil {
					if e = sendFailure(sess, m.ID, "invalid", "本机设置无效"); e != nil {
						return e
					}
					continue
				}
				serial.Lock()
				owner = &cfg
				serial.Unlock()
			} else {
				p, err = server.apply(m)
				if err != nil {
					return err
				}
			}
			allowed = ownerLimits(owner, server)
			authority.setPolicy(allowed)
			stopForMemory := false
			if owner != nil {
				stopForMemory = jobs.SetLocalSettings(*owner, allowed.task, allowed.script)
			} else if scripts {
				jobs.SetPermissions(allowed.task, allowed.script)
			} else if !allowed.task {
				jobs.CancelTier("task")
			}
			if observed != nil && p.Region != nil {
				select {
				case observed <- *p.Region:
				default:
					return errors.New("unexpected concurrent station policy")
				}
			}
			if guest != nil {
				if err := ownerGuestPolicy(ctx, guest, m, p, allowed, owner, guestChanged, stopForMemory); err != nil {
					guest.session.Close()
					if changeOwner {
						return err
					}
				}
			}
			if changeOwner {
				if err = publish(); err != nil {
					return err
				}
				reply, err := proto.NewMsg("reply", m.ID, map[string]bool{"applied": true})
				if err != nil {
					return err
				}
				if err = sess.Send(reply); err != nil {
					return err
				}
			}
			continue
		}
		if !allowed.allows(m) {
			if e = sendFailure(sess, m.ID, "disabled", "当前策略不允许该操作"); e != nil {
				return e
			}
			continue
		}
		var out proto.Msg
		if guest != nil && allowed.native && !station.UsesFixedQueue(m) && (m.T != "jobs" || guest.available()) {
			switch m.T {
			case "vm.files.put", "vm.files.get", "vm.files.cancel":
				if e = guest.fileRequest(ctx, m, sess, folder, publish, &wg); e != nil {
					return e
				}
				continue
			case "vm.ensure", "vm.stop", "exec", "exec.read", "sync.project", "toolchain", "vm.desktop.open", "wait", "cancel", "jobs":
				if e = guest.forward(sess, m); e != nil {
					return e
				}
				continue
			}
		}
		switch m.T {
		case "ls", "du", "get", "put", "mv", "rm", "fixture.folder":
			q, ok := authority.request(m)
			if !ok {
				if e = sendFailure(sess, m.ID, "disabled", "当前策略不允许该操作"); e != nil {
					return e
				}
				continue
			}
			select {
			case files <- q:
				continue
			default:
				out, e = proto.NewMsg("error", m.ID, proto.ErrorBody{Code: "busy", Msg: "文件请求过多"})
			}
		case "jobs":
			out, e = proto.NewMsg("reply", m.ID, station.JobsReply{Jobs: jobs.Summaries()})
		case "run", "script", "wait", "cancel":
			out, e = jobs.Handle(ctx, m)
		default:
			out, e = proto.NewMsg("error", m.ID, proto.ErrorBody{Code: "disabled", Msg: "当前只启用固定任务和测试文件夹"})
		}
		if e != nil {
			return e
		}
		if e = sess.Send(out); e != nil {
			return e
		}
	}
}
func run() error {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "-offline-vm-station-worker":
			return stationWorkerMode(stationToolset{}, true)
		case "-offline-workspace-worker":
			return workspaceWorker()
		case "-offline-pc-receiver":
			return pcDownloadWorker()
		case "-offline-xfer-worker":
			return xferWorker()
		case "-offline-assistant-worker":
			return assistantWorker()
		}
	}
	if len(os.Args) > 1 && os.Args[1] == "-offline-panel-ocr" {
		return runOCRPanel(os.Args[2:])
	}
	if len(os.Args) == 4 && os.Args[1] == "-offline-station-worker" && os.Args[2] == "-table-tools" {
		return stationWorkerMode(stationToolset{dir: os.Args[3], tableOnly: true}, false)
	}
	if (len(os.Args) == 2 || len(os.Args) == 3) && os.Args[1] == "-offline-station-worker" {
		var tools string
		if len(os.Args) == 3 {
			tools = os.Args[2]
		}
		return stationWorker(tools)
	}
	ctx := context.WithValue(context.Background(), stationProcesses{}, true)
	if len(os.Args) == 3 && os.Args[1] == "-offline-host-plan" {
		return installHost(ctx, "host-plan", os.Args[2], "", os.Stdout)
	}
	if len(os.Args) == 4 {
		switch os.Args[1] {
		case "-offline-host-install", "-offline-host-verify", "-offline-host-repair", "-offline-host-remove":
			return installHost(ctx, os.Args[1][len("-offline-"):], os.Args[2], os.Args[3], os.Stdout)
		case "-offline-host-export", "-offline-host-import", "-offline-host-backup",
			"-offline-host-role-export", "-offline-host-role-import", "-offline-host-role-backup", "-offline-host-role-sync":
			return transferHost(ctx, os.Args[1][len("-offline-"):], os.Args[2], os.Args[3], os.Stdout)
		}
	}
	if len(os.Args) == 5 && os.Args[1] == "-offline-host-upgrade" {
		return installHostUpgrade(ctx, os.Args[2], os.Args[3], os.Args[4], os.Stdout)
	}
	if len(os.Args) >= 3 && (os.Args[1] == "-offline-panel-store" || os.Args[1] == "-offline-panel-empty-store") {
		homes, tools, err := storedOptions(os.Args[2], os.Args[3:])
		if err != nil {
			return err
		}
		return serveStoredPanelHomes(os.Args[2], os.Args[1] == "-offline-panel-empty-store", nil, tools, homes)
	}
	if len(os.Args) == 4 && (os.Args[1] == "-offline-bridge-import" || os.Args[1] == "-offline-bridge-export") {
		return transferBridge(ctx, os.Args[1][len("-offline-"):], os.Args[2], os.Args[3], os.Stdout)
	}
	if len(os.Args) >= 2 && os.Args[1] == "-zones-orca" {
		return runLocalOrca(ctx, os.Args[2:], os.Stdin, os.Stdout)
	}
	if len(os.Args) >= 3 {
		switch mode := os.Args[1]; mode {
		case "-offline-zones-store", "-offline-zones-empty-store", "-offline-zones-supervised", "-offline-zones-empty-supervised":
			if mode == "-offline-zones-supervised" || mode == "-offline-zones-empty-supervised" {
				tools, err := storedToolset(os.Args[3:])
				if err != nil {
					return err
				}
				return runSupervised(ctx, os.Stdin, os.Stdout, os.Args[2], mode == "-offline-zones-empty-supervised", tools)
			}
			homes, tools, err := storedOptions(os.Args[2], os.Args[3:])
			if err != nil {
				return err
			}
			return runStoredHomes(ctx, os.Stdin, os.Stdout, os.Args[2], mode == "-offline-zones-empty-store", tools, homes)
		}
	}
	if len(os.Args) >= 2 && os.Args[1] == "-offline-panel" {
		args := os.Args[2:]
		demo := len(args) > 0 && args[0] == "demo"
		if demo {
			args = args[1:]
		}
		tools, err := storedToolset(args)
		if err != nil {
			return err
		}
		return servePanelTools(demo, nil, tools)
	}
	if len(os.Args) == 2 && os.Args[1] == "-offline-zones-vm" {
		return runZones(context.WithValue(ctx, zoneVMFiles{}, true), os.Stdin, os.Stdout)
	}
	if len(os.Args) == 2 && os.Args[1] == "-offline-zones-empty" {
		return streamWithHost(ctx, os.Stdin, os.Stdout, false, true)
	}
	if (len(os.Args) == 2 || len(os.Args) == 3) && os.Args[1] == "-offline-zones-empty-log" {
		return streamWithHost(ctx, os.Stdin, os.Stdout, true, true, os.Args[2:]...)
	}
	if (len(os.Args) == 2 || len(os.Args) == 3) && os.Args[1] == "-offline-zones-log" {
		return runZoneStream(ctx, os.Stdin, os.Stdout, true, os.Args[2:]...)
	}
	if (len(os.Args) == 2 || len(os.Args) == 3) && os.Args[1] == "-offline-zones" {
		return runZones(ctx, os.Stdin, os.Stdout, os.Args[2:]...)
	}
	if len(os.Args) >= 2 && os.Args[1] == "-offline-owner" {
		return serveOwner(os.Args[2:])
	}
	if len(os.Args) == 2 && os.Args[1] == "-offline-ui-mac" {
		return platformSession(ctx, os.Stdin, os.Stdout, true)
	}
	if len(os.Args) == 2 && os.Args[1] == "-offline-ui" {
		return operatorSession(ctx, os.Stdin, os.Stdout)
	}

	if (len(os.Args) != 4 && (len(os.Args) != 7 || os.Args[4] != "-guest-handles")) || os.Args[1] != "-offline-stdio" {
		return errors.New("usage: station -offline-stdio NEW_QA_ROOT PINNED_TOOL_DIR_OR_DASH [-guest-handles IN OUT]")
	}
	d, e := vmagent.OpenDiskProjects(os.Args[2])
	if e != nil {
		return e
	}
	defer d.Close()
	area, e := vmagent.OpenFileArea(d, 4<<30)
	if e != nil {
		return e
	}
	defer area.Close()
	f, e := vmagent.OpenFolderService(area)
	if e != nil {
		return e
	}
	defer f.Close()
	if os.Args[3] != "-" {
		if e = f.UseWindowsTools(os.Args[3]); e != nil {
			return e
		}
	}
	var link *nativeLink
	if len(os.Args) == 7 {
		r, e := inheritedPipe(os.Args[5])
		if e != nil {
			return e
		}
		defer r.Close()
		w, e := inheritedPipe(os.Args[6])
		if e != nil {
			return e
		}
		defer w.Close()
		conn := pipeLink(r, w)
		defer conn.Close()
		ms := mux.New(conn, mux.Config{Initiator: true, WriteTimeout: 30 * time.Second})
		defer ms.Close()
		control := ms.ControlConn()
		defer control.Close()
		link, e = connectNative(control)
		if e != nil {
			return e
		}
		link.streams = ms
		defer link.session.Close()
	}
	a := pipeLink(os.Stdin, os.Stdout)
	defer a.Close()
	return serve(a, f, link)
}

// The guest starts this same binary with a fixed operation name. File
// contents arrive on stdin. The child never interprets command lines.
func runCheckWorker() {
	if len(os.Args) == 3 && os.Args[1] == "-offline-worker" {
		os.Exit(vmagent.OfflineWorker(os.Args[2], os.Stdin, os.Stdout))
	}
}

func main() {
	runCheckWorker()
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

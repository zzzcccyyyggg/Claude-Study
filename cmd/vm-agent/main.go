// Reconstructed VM handlers plus an offline station adapter for cross-process QA.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"time"
	"wscompute/internal/localpair"
	"wscompute/mux"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

type fixture struct {
	FileMux                       bool
	Desktop                       station.DesktopProfile
	FixtureTools, FixturePackages []string
	FixtureDesktop                bool
	Jobs                          []proto.ActiveJob
	State                         struct {
		Station proto.StationStatus
		Caps    []string
	}
	Output []struct {
		Text    string
		Segment int64
		Exit    vmproto.ExecExit
	}
}

// Policy is a station-to-guest notification. It has no request ID or reply.
func (d *desktop) applyPolicy(m proto.Msg) error {
	return d.applyPolicyContext(context.Background(), m)
}

func (d *desktop) applyPolicyContext(ctx context.Context, m proto.Msg) error {
	var p proto.Policy
	if m.T != "policy" || m.ID != 0 || station.DecodeStrict(m.Body, &p) != nil {
		d.nativeAccess(false)
		d.jobs.SetNativeAllowed(false)
		if d.fixed != nil {
			d.fixed.SetPermissions(false, false)
		}
		return errors.New("invalid station policy")
	}
	allowed := slices.Contains(p.Allowed, "native")
	validRegion := p.Region == nil || vmagent.ValidGuestRegion(*p.Region)
	if d.fixed != nil {
		allowed = allowed && d.supports("native")
		task := d.supports("task") && slices.Contains(p.Allowed, "task")
		script := d.supports("script") && slices.Contains(p.Allowed, "script")
		if validRegion {
			d.fixed.SetPermissions(task, script)
		} else {
			d.fixed.RestrictPermissions(task, script)
		}
	}
	// Invalid region data cannot grant native access or replace a live setup.
	// A withdrawal still cancels workers even if the attached region is invalid.
	if !allowed {
		d.nativeAccess(false)
		d.jobs.SetNativeAllowed(false)
		if err := d.stopRevoked(ctx); err != nil {
			return err
		}
	}
	if !validRegion {
		return nil
	}
	if allowed {
		d.nativeAccess(true)
		d.jobs.SetNativeAllowed(true)
	}
	if p.Region == nil {
		return nil
	}
	return d.updateRegionContext(ctx, *p.Region)
}
func run() error {
	if len(os.Args) != 7 || os.Args[1] != "-replay" || os.Args[3] != "-home" || os.Args[5] != "-local-fd" {
		return errors.New("usage: vm-agent -replay fixture.json -home PRIVATE_DIR -local-fd N")
	}
	var cfg fixture
	raw, err := os.ReadFile(os.Args[2])
	if err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	c, err := localpair.FromFD(os.Args[6])
	if err != nil {
		return err
	}
	defer c.Close()
	var ms *mux.Session
	if cfg.FileMux {
		ms = mux.New(c, mux.Config{WriteTimeout: 30 * time.Second})
		defer ms.Close()
		c = ms.ControlConn()
		defer c.Close()
	}
	store, err := vmagent.OpenDiskProjects(os.Args[4])
	if err != nil {
		return err
	}
	defer store.Close()
	history, err := vmagent.NewOutputHistory(os.Args[4])
	if err != nil {
		return err
	}
	defer history.Close()
	jobs := vmagent.NewLocalJobs(store, history)
	defer jobs.Close()
	if len(cfg.FixtureTools)+len(cfg.FixturePackages) > 0 {
		if e := jobs.SeedToolReceipts(cfg.FixtureTools, cfg.FixturePackages); e != nil {
			return e
		}
	}
	for _, row := range cfg.Output {
		if err = history.Start(row.Exit.ID, row.Segment); err != nil {
			return err
		}
		if err = history.Append(row.Exit.ID, []byte(row.Text)); err != nil {
			return err
		}
		if err = history.Finish(row.Exit); err != nil {
			return err
		}
	}
	n, err := proto.Handshake(c, proto.Hello{Role: "station", Min: 1, Max: 1, Caps: cfg.State.Caps}, 5*time.Second)
	if err != nil {
		return err
	}
	if n.Peer.Role != "gate" {
		return errors.New("unexpected fixture role")
	}
	s := proto.NewSession(c, n, 0, 0)
	defer s.Close()
	initial := cfg.State.Station
	d := &desktop{region: cfg.Desktop.Region, power: station.NewPower(cfg.Desktop, initial, time.Now()), initial: initial, jobs: jobs, projects: store, session: s, copies: map[string]context.CancelFunc{}}
	d.page.Enabled = cfg.FixtureDesktop
	var folder *vmagent.FolderService
	{
		remaining := int64(-1)
		if initial.LimitMB > 0 {
			remaining = max(0, initial.LimitMB-initial.UsedMB) << 20
		}
		area, openErr := vmagent.OpenFileArea(store, remaining)
		if openErr != nil {
			return openErr
		}
		defer area.Close()
		if slices.Contains(cfg.State.Caps, "vm-files") {
			d.files = area
		}
		d.area = area
		folder, err = vmagent.OpenFolderService(area)
		if err != nil {
			return err
		}
		defer folder.Close()
		if err = d.attachFixed(folder); err != nil {
			return err
		}
		defer d.fixed.Close()
	}
	if err = d.publishLocked(d.power.State()); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	defer func() {
		cancel()
		s.Close()
		if ms != nil {
			ms.Close()
		}
		workers.Wait()
	}()
	if ms != nil {
		workers.Add(1)
		go func() { defer workers.Done(); d.acceptCopies(ctx, ms, &workers) }()
	}
	workers.Add(1)
	go func() {
		defer workers.Done()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			changed := false
			select {
			case <-ctx.Done():
				return
			case <-d.fixed.Changes():
				d.mu.Lock()
				e := d.publishLocked(d.power.State())
				d.mu.Unlock()
				if e != nil {
					s.Close()
					return
				}
				continue
			case <-jobs.Changes():
				changed = true
			case <-tick.C:
			}
			if d.update(ctx, changed) != nil {
				s.Close()
				return
			}
		}
	}()
	reply := func(m proto.Msg) error {
		if station.UsesFixedQueue(m) {
			response, e := d.fixed.Handle(ctx, m)
			if e != nil {
				return e
			}
			return s.Send(response)
		}
		switch m.T {
		case "ls", "du", "rm", "mv", "put", "get", "fixture.folder":
			response, err := folder.HandleWithProgress(ctx, m, s.Send)
			if err != nil {
				return err
			}
			if response.T == "reply" && (m.T == "put" || m.T == "rm" || m.T == "fixture.folder" && folderCommit(m)) {
				d.mu.Lock()
				err = d.publishLocked(d.power.State())
				d.mu.Unlock()
				if err != nil {
					return err
				}
			}
			return s.Send(response)
		case "vm.ensure", "vm.stop":
			return d.controlContext(ctx, m)
		case "vm.files.put", "vm.files.get", "vm.files.cancel":
			if ms != nil {
				return d.reject(m, "disabled", "请使用独立文件流")
			}
			return d.fileRequest(ctx, m, &workers)
		case "vm.desktop.open":
			return d.openPage(m)
		case "jobs":
			return d.publishJobs(m, cfg.Jobs)
		case "exec", "sync.project", "toolchain":
			if !d.ready() {
				return d.reject(m, "vm_off", "虚拟机尚未就绪")
			}
		}
		response, err := jobs.StationRequest(ctx, vmproto.Msg(m), nil)
		if err != nil {
			return err
		}
		// The PC client uses the public-facing station error name.
		if response.T == "error" {
			var body vmproto.ErrorBody
			if response.Decode(&body) == nil && body.Code == "not_found" {
				body.Code = "notfound"
				response, err = vmproto.NewMsg("error", response.ID, body)
				if err != nil {
					return err
				}
			}
		}
		return s.Send(proto.Msg(response))
	}
	// A long poll must not block cancellation or keepalive processing.
	reads := make(chan struct{}, 16)
	// Keep control messages responsive while the filesystem is busy.
	files := make(chan proto.Msg, 16)
	workers.Add(1)
	go func() {
		defer workers.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-files:
				if reply(m) != nil {
					s.Close()
					return
				}
			}
		}
	}()
	for {
		m, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch m.T {
		case "policy":
			if err = d.applyPolicyContext(ctx, m); err != nil {
				return err
			}
			continue
		case "ls", "du", "rm", "mv", "put", "get", "fixture.folder":
			select {
			case files <- m:
			default:
				if err = d.reject(m, "busy", "文件请求过多"); err != nil {
					return err
				}
			}
			continue
		}
		if m.T != "exec.read" {
			if err = reply(m); err != nil {
				return err
			}
			continue
		}
		select {
		case reads <- struct{}{}:
			// Capture the request before starting the long poll. Recv reuses the
			// loop variable on the next iteration, so the worker must own this
			// message identity and its output cursor.
			msg := m
			workers.Add(1)
			go func() {
				defer func() { <-reads; workers.Done() }()
				if reply(msg) != nil {
					s.Close()
				}
			}()
		default:
			busy, _ := proto.NewMsg("error", m.ID, proto.ErrorBody{Code: "busy", Msg: "输出读取请求过多"})
			if err = s.Send(busy); err != nil {
				return err
			}
		}
	}
}
func main() {
	if len(os.Args) == 2 && os.Args[1] == "--configure-tool-proxies" {
		os.Exit(vmagent.ToolProxyHelper())
	}
	if len(os.Args) == 3 && os.Args[1] == "-offline-worker" {
		os.Exit(vmagent.OfflineWorker(os.Args[2], os.Stdin, os.Stdout))
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

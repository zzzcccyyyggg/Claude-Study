package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
	"wscompute/workspace"
)

// Local operator-side fixture, separate from the guest RPC channel. One
// request and one reply per line. There is no HTTP listener or real account.
type operatorRequest struct {
	Method      string          `json:"method"`
	Path        string          `json:"path"`
	Body        json.RawMessage `json:"body,omitempty"`
	Binary      []byte          `json:"binary,omitempty"`
	ContentType string          `json:"content_type,omitempty"`
	Sample      string          `json:"sample,omitempty"`
}
type operatorReply struct {
	Status int               `json:"status"`
	Header map[string]string `json:"headers,omitempty"`
	Body   any               `json:"body"`
}
type operatorPanel struct {
	view        *station.VMUI
	region      proto.WorkspaceRegion
	worker      *vmagent.LocalJobs
	guest       *vmagent.GuestSession
	maintenance station.Maintenance
	viewer      station.Viewer
	importer    station.VMImporter
	archive     []byte
	update      station.UpdatePanel
	pairing     station.PairPanel
	reconnect   *operatorReconnect
	closeDisk   func()
}

func newPanel(now time.Time, worker *vmagent.LocalJobs) *operatorPanel {
	tiers := []string{"task", "native"}
	profile := station.DesktopProfile{Host: station.HostFacts{MemoryMB: 16384, CPUCount: 8, FreeBytes: 70 << 30, DiskBytes: 10 << 30, HasDisk: true},
		Region: proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"}}
	state := proto.StationStatus{Tiers: tiers, VMState: "off", Workload: &proto.Workload{MaxJobs: 4, CPUPercent: 50, MemoryMB: 4096}}
	ui := &station.VMUI{Power: station.NewPower(profile, state, now), Supported: tiers,
		Status: station.Status{Online: true, Paired: true, Allowed: tiers, Effective: tiers, Since: now}}
	// Entirely synthetic release members can only validate the offline check path.
	member := func(label string) station.VMAsset {
		data := []byte("inert fixture: " + label)
		return station.VMAsset{Name: label, Data: data, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	m := station.Maintenance{Installed: []station.VMAsset{member("qa-guest")}, Desktop: []station.VMAsset{member("qa-desktop")},
		Disk: station.VMWorkDisk{ID: "first-disk"}, ImageVersion: "qa-image", QEMUVersion: "qa-hypervisor", DesktopVersion: "qa-desktop"}
	p := &operatorPanel{view: ui, region: profile.Region, worker: worker, maintenance: m, update: station.NewUpdatePanel("1.6.7", "1.6.8")}
	a, blob, e := station.FixtureVMArchive("qa-guest.zip", m.Installed)
	if e == nil {
		p.importer.Archives = []station.VMArchive{a}
		p.archive = blob
	}
	return p
}
func (p *operatorPanel) detach() {
	if p.guest != nil {
		p.guest.Close()
		p.guest = nil
	}
}
func (p *operatorPanel) reconcile(ctx context.Context, now time.Time, restart bool) error {
	view := p.view.Power.View(p.view.Activity)
	if view.State != "running" || restart {
		p.detach()
	}
	if view.State != "running" {
		return nil
	}
	if p.guest == nil {
		p.guest = p.worker.AttachGuest()
		setup := vmproto.Setup{UnixMs: now.UnixMilli(), TZ: p.region.Timezone, Lang: p.region.Locale, CPUs: view.CPUs, MemMB: view.RunningMemoryMB}
		m, e := vmproto.NewMsg("setup", 0, setup)
		if e != nil {
			return e
		}
		if _, e = p.guest.Handle(ctx, m); e != nil {
			p.detach()
			return e
		}
	}
	m, e := vmproto.NewMsg("disk.limit", 0, vmproto.DiskLimit{GB: view.DiskGB})
	if e != nil {
		return e
	}
	_, e = p.guest.Handle(ctx, m)
	return e
}
func (p *operatorPanel) call(ctx context.Context, now time.Time, q operatorRequest) (operatorReply, error) {
	var r station.VMUIReply
	previous := p.view.ConnectionEpoch()
	route, _, _ := strings.Cut(q.Path, "?")
	if route != "/api/pair" && route != "/api/vm/import-package" {
		route = q.Path
	}
	switch route {
	case "connection.request", "connection.confirm":
		return p.connectionFixture(ctx, now, q), nil
	case "pair.request", "pair.result", "pair.timeout":
		if q.Method != "FIXTURE" || q.Binary != nil || q.ContentType != "" ||
			(route == "pair.request" && q.Body != nil) || (route != "pair.request" && q.Sample != "") {
			return operatorReply{Status: 400, Body: "无效的登记事件"}, nil
		}
		if route == "pair.request" {
			r = p.pairing.Register(now, p.view, q.Sample, workspace.StationDeviceFingerprint(q.Sample))
		} else {
			r = p.pairing.RegistrationResult(now, p.view, q.Body, route == "pair.timeout")
		}
	case "pair.complete":
		// Separate fixture callback. The owner API cannot accept a peer receipt.
		var event struct {
			ID string `json:"pairId"`
			OK *bool  `json:"ok"`
		}
		if q.Method != "FIXTURE" || station.DecodeStrict(q.Body, &event) != nil || event.OK == nil {
			return operatorReply{Status: 400, Body: "无效的测试事件"}, nil
		}
		r = p.pairing.Complete(now, p.view, event.ID, *event.OK)
	case "/api/pair", "/api/vm/import-package":
		if q.Body != nil && q.Binary != nil || q.Sample != "" && (q.Body != nil || q.Binary != nil) {
			return operatorReply{Status: 400, Body: "重复提交"}, nil
		}
		mime := q.ContentType
		if mime == "" && q.Body == nil {
			mime = "application/octet-stream"
		}
		if q.Sample != "" {
			if route != "/api/vm/import-package" || q.Sample != "qa-guest.zip" {
				return operatorReply{Status: 400, Body: "未知测试包"}, nil
			}
			q.Binary = p.archive
		}
		if route == "/api/pair" {
			r = p.pairing.Handle(now, p.view, q.Method, q.Path, mime, q.Binary)
		} else {
			r = p.importer.Import(&p.maintenance, q.Method, q.Path, mime, q.Binary)
		}
	case "/api/vm/verify":
		if q.Method == "POST" {
			r = p.importer.Verify(&p.maintenance, p.view, q.Body)
		} else {
			r = p.maintenance.Handle(now, p.view, q.Method, q.Path, q.Body)
		}
	case "/api/vm/viewer":
		r = p.viewer.Handle(now, p.view, &p.maintenance, q.Method, q.Path, "", q.Body)
	case "/api/update/check", "/api/install-update":
		r = p.update.Handle(p.view, q.Method, q.Path, q.Body)
	case "/api/vm/tools", "/api/vm/tools/remove":
		r = p.guest.HandleToolsUI(ctx, q.Method, q.Path, q.Body)
	default:
		r = p.maintenance.Handle(now, p.view, q.Method, q.Path, q.Body)
	}
	if previous != p.view.ConnectionEpoch() {
		p.replayTransition(q, r)
	}
	if r.Status == 200 && q.Path == "/api/vm/clear" {
		if e := p.replaceDisk(false); e != nil {
			return operatorReply{}, e
		}
	}
	if r.Status == 200 && (q.Method == "POST" || q.Method == "FIXTURE") {
		if e := p.reconcile(ctx, now, q.Path == "/api/vm/restart"); e != nil {
			return operatorReply{}, e
		}
	}
	p.viewer.Sync(now, p.view, &p.maintenance)
	r = p.pairing.Decorate(p.update.Decorate(p.view, q.Path, r))
	var body any = string(r.Body)
	if r.Status == 204 {
		body = nil
	}
	if json.Valid(r.Body) && r.Header["Content-Type"] == "application/json" {
		body = json.RawMessage(r.Body)
	}
	return operatorReply{r.Status, r.Header, body}, nil
}
func (p *operatorPanel) replaceDisk(seed bool) error {
	// No caller-supplied filesystem paths. The only disposable directory is
	// created here and closed before it is released.
	dir, e := os.MkdirTemp("", "wscompute-panel-")
	if e != nil {
		return e
	}
	store, e := vmagent.OpenDiskProjects(dir)
	if e != nil {
		os.RemoveAll(dir)
		return e
	}
	history, e := vmagent.NewOutputHistory(dir)
	if e != nil {
		store.Close()
		os.RemoveAll(dir)
		return e
	}
	jobs := vmagent.NewLocalJobs(store, history)
	cleanup := func() { jobs.Close(); history.Close(); store.Close(); os.RemoveAll(dir) }
	if seed {
		if e = jobs.SeedToolReceipts([]string{"go@1.26"}, []string{"jq"}); e != nil {
			cleanup()
			return e
		}
	}
	p.detach()
	if p.closeDisk != nil {
		p.closeDisk()
	}
	p.worker, p.closeDisk = jobs, cleanup
	return nil
}
func operatorSession(ctx context.Context, r io.Reader, w io.Writer) error {
	return platformSession(ctx, r, w, false)
}
func platformSession(ctx context.Context, r io.Reader, w io.Writer, mac bool) error {
	panel := newPanel(time.Now(), nil)
	if mac {
		panel.update.Platform = "darwin"
		panel.pairing.Mac = true
	}
	if e := panel.replaceDisk(true); e != nil {
		return e
	}
	defer func() { panel.detach(); panel.closeDisk() }()
	in := bufio.NewScanner(r)
	enc := json.NewEncoder(w)
	for in.Scan() {
		if e := ctx.Err(); e != nil {
			return e
		}
		raw := bytes.TrimSpace(in.Bytes())
		var q operatorRequest
		if len(raw) > 8192 || station.DecodeStrict(raw, &q) != nil || q.Method == "" || q.Path == "" || len(q.Path) > 128 ||
			!validConnectionEnvelope(raw, q.Path) {
			if e := enc.Encode(operatorReply{Status: 400, Body: "请求格式不正确"}); e != nil {
				return e
			}
			continue
		}
		out, e := panel.call(ctx, time.Now(), q)
		if e != nil {
			return errors.New("offline guest setup failed")
		}
		if e = enc.Encode(out); e != nil {
			return e
		}
	}
	return in.Err()
}

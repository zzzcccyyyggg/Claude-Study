package main

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

type desktopFiles interface {
	Copy(context.Context, bool, station.VMFileRequest) (station.VMFileResult, error)
	AddedBytes() int64
	Close() error
}

// desktop owns the offline controller and serializes status events. Slow file
// copies run outside the lock so stop, status and cancellation stay responsive.
type desktop struct {
	mu            sync.Mutex
	guest         *vmagent.GuestSession
	region        proto.WorkspaceRegion
	page          station.DesktopMailbox
	power         *station.Power
	session       *proto.Session
	initial       proto.StationStatus
	jobs          *vmagent.LocalJobs
	fixed         *vmagent.FixedJobs
	projects      *vmagent.DiskProjects
	files         desktopFiles
	area          *vmagent.FileArea
	copies        map[string]context.CancelFunc
	nativeRevoked bool
}

func (d *desktop) activityLocked() station.GuestActivity {
	a := station.GuestActivity{Jobs: len(d.jobs.List(true)), Copies: len(d.copies)}
	if d.projects.SyncActive() {
		a.Copies++
	}
	return a
}

// A region change reconfigures the existing session. Keep its task history,
// active sync transaction and disk settings intact.
func (d *desktop) updateRegion(region proto.WorkspaceRegion) error {
	return d.updateRegionContext(context.Background(), region)
}

func (d *desktop) updateRegionContext(ctx context.Context, region proto.WorkspaceRegion) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if region == d.region {
		return nil
	}
	next := *d.power
	now := time.Now()
	states, e := next.SetRegionContext(ctx, now, region)
	if e != nil {
		return e
	}
	if len(states) > 0 && d.guest != nil {
		q, ready := d.guest.CurrentSetup()
		if !ready {
			return errors.New("guest configuration unavailable")
		}
		q.UnixMs = now.UnixMilli()
		q.TZ, q.Lang = region.Timezone, region.Locale
		if e = q.Validate(); e != nil {
			return e
		}
		m, e := vmproto.NewMsg("setup", 0, q)
		if e != nil {
			return e
		}
		if e = d.publishLocked(states[0]); e != nil {
			return e
		}
		if _, e = d.guest.Handle(context.Background(), m); e != nil {
			return e
		}
		states = states[1:]
	}
	*d.power = next
	d.region = region
	for _, s := range states {
		if e = d.publishLocked(s); e != nil {
			return e
		}
	}
	return nil
}
func (d *desktop) configureGuestLocked(state string) error {
	if state == "off" || state == "error" {
		if d.guest != nil {
			_, e := d.guest.Handle(context.Background(), vmproto.Msg{T: "shutdown"})
			d.guest.Close()
			d.guest = nil
			return e
		}
		return nil
	}
	if state != "running" || d.guest != nil {
		return nil
	}
	view := d.power.View(station.GuestActivity{})
	g := d.jobs.AttachGuest()
	setup := vmproto.Setup{UnixMs: time.Now().UnixMilli(), TZ: d.region.Timezone, Lang: d.region.Locale, CPUs: view.CPUs, MemMB: view.RunningMemoryMB}
	for _, step := range []struct {
		kind string
		body any
	}{{"setup", setup}, {"disk.limit", vmproto.DiskLimit{GB: view.DiskGB}}} {
		m, e := vmproto.NewMsg(step.kind, 0, step.body)
		if e == nil {
			_, e = g.Handle(context.Background(), m)
		}
		if e != nil {
			g.Close()
			return e
		}
	}
	d.guest = g
	return nil
}
func (d *desktop) publishLocked(state string) error {
	if e := d.configureGuestLocked(state); e != nil {
		return e
	}
	if state == "off" && d.fixed != nil && d.power.ReservedMB() == 0 {
		d.fixed.ReleaseVM()
	}
	st := d.initial
	st.VMState = state
	if state != "running" && state != "configuring" {
		d.page.Reset()
	}
	// Use one visible snapshot so a queued job cannot also be counted as
	// running if a worker becomes free while we publish. The fixture's
	// background queue is independent of the jobs admitted in this session.
	var running []proto.ActiveJob
	if d.fixed != nil {
		for _, job := range d.fixed.List(false) {
			switch job.State {
			case "queued":
				// Stay within the native station's telemetry range on both
				// 32-bit and 64-bit builds. Never turn an invalid base into zero.
				if st.Queue >= 0 && st.Queue < math.MaxInt && int64(st.Queue) < 1<<53 {
					st.Queue++
				}
			case "running", "cancelling":
				running = append(running, job)
			}
		}
	}
	if st.Workload != nil {
		load := *st.Workload
		load.Running = append(d.jobs.List(true), load.Running...)
		if len(running) > 0 {
			load.Running = append(running, load.Running...)
		}
		st.Workload = &load
	}
	if d.area != nil {
		st.UsedMB += (d.area.AddedBytes() + (1 << 20) - 1) >> 20
	}
	m, err := proto.NewMsg("station.status", 0, st)
	if err != nil {
		return err
	}
	return d.session.Send(m)
}
func (d *desktop) update(ctx context.Context, jobsChanged bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if jobsChanged {
		d.power.Touch(now)
		return d.publishLocked(d.power.State())
	}
	states, err := d.power.ExpireIdleContext(ctx, now, d.activityLocked())
	if err != nil {
		return err
	}
	for _, s := range states {
		if err := d.publishLocked(s); err != nil {
			return err
		}
	}
	return nil
}
func (d *desktop) control(m proto.Msg) error {
	return d.controlContext(context.Background(), m)
}

func (d *desktop) controlContext(ctx context.Context, m proto.Msg) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var states []string
	var err error
	switch m.T {
	case "vm.ensure":
		if d.nativeRevoked {
			return d.reject(m, "disabled", "当前策略不允许使用虚拟机")
		}
		if d.fixed == nil {
			states, err = d.power.EnsureContext(ctx, time.Now())
		} else {
			states, err = d.power.EnsureWithReservation(ctx, time.Now(), d.fixed)
		}
	case "vm.stop":
		states, err = d.power.StopContext(ctx, d.activityLocked())
	}
	if err != nil {
		var e *station.PowerError
		if errors.As(err, &e) {
			return d.reject(m, e.Code, e.Message)
		}
		return err
	}
	for _, s := range states {
		if err = d.publishLocked(s); err != nil {
			return err
		}
	}
	return d.reply(m, "reply", struct{}{})
}
func (d *desktop) reply(m proto.Msg, kind string, body any) error {
	res, e := proto.NewMsg(kind, m.ID, body)
	if e != nil {
		return e
	}
	return d.session.Send(res)
}

// A direct replay combines VM jobs, fixed jobs and recorded rows in that
// order. Only the fixed queue supplies step and message.
func (d *desktop) publishJobs(m proto.Msg, recorded []proto.ActiveJob) error {
	vm, fixed := d.jobs.List(false), d.fixed.Summaries()
	rows := make([]station.JobSummary, 0, len(vm)+len(fixed)+len(recorded))
	for _, job := range vm {
		rows = append(rows, station.JobSummary{ActiveJob: job})
	}
	rows = append(rows, fixed...)
	for _, job := range recorded {
		rows = append(rows, station.JobSummary{ActiveJob: job})
	}
	return d.reply(m, "reply", station.JobsReply{Jobs: rows})
}

func (d *desktop) reject(m proto.Msg, code, msg string) error {
	return d.reply(m, "error", proto.ErrorBody{Code: code, Msg: msg})
}

func (d *desktop) fileRequest(parent context.Context, m proto.Msg, wg *sync.WaitGroup) error {
	q, err := station.DecodeFileRequest(m.T, m.Body)
	if err != nil {
		return d.reject(m, "badrequest", err.Error())
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if m.T == "vm.files.cancel" {
		stop, found := d.copies[q.ID]
		if found {
			stop()
		}
		return d.reply(m, "reply", map[string]bool{"found": found})
	}
	if d.nativeRevoked || d.files == nil || d.power.State() != "running" {
		return d.reject(m, "vm_off", "虚拟机没有开机")
	}
	if _, ok := d.copies[q.ID]; ok {
		return d.reject(m, "busy", "文件复制编号重复")
	}
	if len(d.copies) >= 16 {
		return d.reject(m, "busy", "文件复制请求过多")
	}
	ctx, cancel := context.WithCancel(parent)
	d.copies[q.ID] = cancel
	d.power.Touch(time.Now())
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		result, err := d.files.Copy(ctx, m.T == "vm.files.put", q)
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.copies, q.ID)
		d.power.Touch(time.Now())
		var e *vmproto.Error
		switch {
		case errors.As(err, &e):
			err = d.reject(m, e.Code, e.Msg)
		case errors.Is(err, context.Canceled):
			err = d.reject(m, "cancelled", "复制已取消")
		case err != nil:
			err = d.reject(m, "copy", "文件复制失败，请核对文件和目标目录")
		default:
			if err = d.publishLocked(d.power.State()); err == nil {
				err = d.reply(m, "reply", result)
			}
		}
		if err != nil {
			d.session.Close()
		}
	}()
	return nil
}

func (d *desktop) ready() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.nativeRevoked || d.power.State() != "running" {
		return false
	}
	d.power.Touch(time.Now())
	return true
}

func folderCommit(m proto.Msg) bool {
	var x struct {
		Op string `json:"op"`
	}
	return m.Decode(&x) == nil && x.Op == "commit"
}

func (d *desktop) openPage(m proto.Msg) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var q vmproto.DesktopOpen
	if station.DecodeStrict(m.Body, &q) != nil || q.Validate() != nil {
		return d.reject(m, "bad_request", "只允许虚拟机回环网址")
	}
	if d.nativeRevoked || d.power.State() != "running" {
		return d.reject(m, "vm_off", "虚拟机尚未就绪")
	}
	if !d.page.Deliver(q) {
		return d.reject(m, "desktop_off", "虚拟机桌面未连接")
	}
	d.power.Touch(time.Now())
	return d.reply(m, "reply", struct{}{})
}

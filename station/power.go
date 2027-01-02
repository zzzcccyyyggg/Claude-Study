package station

import (
	"context"
	"slices"
	"time"
	"wscompute/proto"
)

// DesktopProfile is supplied by the owner of the offline fixture. PC requests
// cannot change the resource budget, boot policy or workspace region.
type DesktopProfile struct {
	Host        HostFacts             `json:"host"`
	Region      proto.WorkspaceRegion `json:"region"`
	Preferences VMResourcePatch       `json:"preferences"`
}

// GuestActivity separates task/copy leases from live port clients. An idle
// workspace stream does not itself keep the guest awake.
type GuestActivity struct{ Jobs, Copies, Ports int }

func (a GuestActivity) busy() bool { return a.Jobs > 0 || a.Copies > 0 || a.Ports > 0 }

// Power models the desktop controller. Its owner serializes calls and publishes
// state changes. Host access remains disabled until a VMLifecycle is explicitly
// attached with SetVMLifecycle.
type Power struct {
	profile            DesktopProfile
	limits             Settings
	state              string
	lastUse            time.Time
	allocationMB, cpus int
	applied            proto.WorkspaceRegion
	manualSeq          uint64 // includes interrupted attempts
	bootSeq            uint64 // completed or newly observed boots only
	manual             *manualTransition
	lifecycle          VMLifecycle
	target             VMTarget
}

func NewPower(profile DesktopProfile, initial proto.StationStatus, now time.Time) *Power {
	s := Settings{Paused: initial.Paused, Tiers: slices.Clone(initial.Tiers)}
	if load := initial.Workload; load != nil {
		s.CPUPercent, s.MaxJobs, s.MemoryMB = load.CPUPercent, load.MaxJobs, load.MemoryMB
	}
	p := &Power{profile: profile, limits: s, state: initial.VMState, lastUse: now}
	if p.state == "" {
		p.state = "off"
	}
	if p.state == "running" {
		p.allocate()
	}
	return p
}

// SetResourceLimits changes the next boot's local resources. An existing
// allocation stays charged until StopContext has actually completed.
func (p *Power) SetResourceLimits(s Settings) {
	p.limits.MaxJobs, p.limits.CPUPercent, p.limits.MemoryMB = s.MaxJobs, s.CPUPercent, s.MemoryMB
}

// ResourceLimits projects only host-clamped numeric fields. Policy and
// recorded activity must not become new queue permissions or jobs.
func (p *Power) ResourceLimits() Settings {
	h := p.profile.Host
	s := p.limits.Limits(h.MemoryMB, h.CPUCount)
	return Settings{MaxJobs: s.MaxJobs, CPUPercent: s.CPUPercent, MemoryMB: s.MemoryMB}
}

func (p *Power) allocate() {
	p.bootSeq++
	p.allocationMB = p.limits.VMResources(p.profile.Host, p.profile.Preferences).MemoryMB
	p.cpus = p.limits.guestCPUs(p.profile.Host)
	p.applied = p.profile.Region
}
func (p *Power) State() string { return p.state }
func (p *Power) Touch(now time.Time) {
	if now.After(p.lastUse) {
		p.lastUse = now
	}
}
func (p *Power) View(a GuestActivity) VMConfigView {
	s := p.limits.VMResources(p.profile.Host, p.profile.Preferences)
	s.RunningMemoryMB, s.CPUs, s.Jobs = p.allocationMB, p.cpus, a.Jobs
	s.CanClear = s.HasDisk && p.allocationMB == 0 && (p.state == "off" || p.state == "error")
	return VMConfigView{VMResourceState: s, State: p.state, CanRestart: p.state == "running"}
}
func (p *Power) Save(next VMResourcePatch, a GuestActivity) error {
	prefs, err := p.profile.Preferences.ApplyPatch(next, p.View(a))
	if err == nil {
		p.profile.Preferences = prefs
	}
	return err
}

func (p *Power) ReservedMB() int {
	if p.allocationMB == 0 {
		return 0
	}
	return p.allocationMB + QEMUReserveMB
}
func (p *Power) Budget(capMB int) Budget {
	h := p.profile.Host
	return p.limits.TaskBudget(h.MemoryMB, h.CPUCount, p.ReservedMB(), capMB)
}

type PowerError struct{ Code, Message string }

func (e *PowerError) Error() string { return e.Message }

// SetRegion represents a change from the local configuration owner. A region
// update on a stopped guest does not implicitly start it.
func (p *Power) SetRegion(now time.Time, r proto.WorkspaceRegion) ([]string, error) {
	return p.SetRegionContext(context.Background(), now, r)
}

// SetRegionContext stages a region change and carries cancellation through a
// running guest's lifecycle check. A failed running transition restores the
// previous region so a cancelled or failed host operation cannot leave local
// settings ahead of the guest.
func (p *Power) SetRegionContext(ctx context.Context, now time.Time, r proto.WorkspaceRegion) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !r.Valid() {
		return nil, &PowerError{"region", "隔离区时区或语言无效"}
	}
	previous := p.profile.Region
	p.profile.Region = r
	if p.state != "running" {
		return nil, nil
	}
	states, err := p.EnsureContext(ctx, now)
	if err != nil {
		p.profile.Region = previous
		return nil, err
	}
	return states, nil
}

// Ensure uses the automatic-start branch. A previous failed boot needs
// owner intervention. A running guest only reconfigures if the region changed.
func (p *Power) Ensure(now time.Time) ([]string, error) {
	return p.EnsureContext(context.Background(), now)
}

// EnsureContext invokes the optional host lifecycle before committing local state.
func (p *Power) EnsureContext(ctx context.Context, now time.Time) ([]string, error) {
	return p.EnsureWithReservation(ctx, now, nil)
}

// VMReservation serializes a cold boot against the fixed task queue.
// Its owner releases the charge after the guest has actually shut down.
type VMReservation interface {
	ReserveVM(mb int) error
	ReleaseVM()
}

// EnsureWithReservation does not charge an existing guest a second time.
// A failed start releases only the charge acquired by this attempt.
func (p *Power) EnsureWithReservation(ctx context.Context, now time.Time, queue VMReservation) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.manual != nil {
		return nil, &PowerError{"busy", "请等待机主的开关机操作完成"}
	}
	if p.limits.Paused || !slices.Contains(p.limits.Tiers, "native") {
		return nil, &PowerError{"disabled", "电脑或隔离区未启用③，或算力站已暂停"}
	}
	switch p.state {
	case "off", "starting", "configuring", "running":
	default:
		return nil, &PowerError{"vm_off", "虚拟机正在关机或上次开机失败，请查看算力站设置"}
	}
	if !p.profile.Region.Valid() {
		return nil, &PowerError{"region", "尚未收到配对隔离区的时区和语言"}
	}
	p.Touch(now)
	if p.state == "running" && p.applied == p.profile.Region {
		return nil, nil
	}
	if p.state == "running" {
		p.applied = p.profile.Region
		p.state = "running"
		return []string{"configuring", "running"}, nil
	}
	v := p.View(GuestActivity{})
	if v.MemoryMB < MinGuestMB {
		return nil, &PowerError{"memory", "算力站内存上限不足以容纳虚拟机和 QEMU"}
	}
	reserve := queue != nil && p.ReservedMB() == 0
	if reserve {
		if err := queue.ReserveVM(v.MemoryMB + QEMUReserveMB); err != nil {
			return nil, err
		}
	}
	if err := p.lifecycleEnsure(ctx); err != nil {
		if reserve {
			queue.ReleaseVM()
		}
		return nil, err
	}
	p.allocate()
	phase := "starting"
	if p.state == "configuring" {
		phase = "configuring"
	}
	p.state = "running"
	return []string{phase, "running"}, nil
}

func (p *Power) Stop(a GuestActivity) ([]string, error) {
	return p.StopContext(context.Background(), a)
}

// StopContext invokes the optional host lifecycle before releasing reservations.
func (p *Power) StopContext(ctx context.Context, a GuestActivity) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.busy() {
		return nil, &PowerError{"busy", "虚拟机还有任务或连接正在使用"}
	}
	if p.state == "off" {
		return nil, nil
	}
	if err := p.lifecycleStop(ctx); err != nil {
		return nil, err
	}
	p.manual = nil
	p.allocationMB, p.cpus = 0, 0
	p.applied = proto.WorkspaceRegion{}
	p.state = "off"
	return []string{"stopping", "off"}, nil
}

func (p *Power) ExpireIdle(now time.Time, a GuestActivity) []string {
	states, _ := p.ExpireIdleContext(context.Background(), now, a)
	return states
}

// ExpireIdleContext applies the automatic idle-stop policy through the same
// lifecycle and cancellation boundary as an explicit stop. The legacy
// ExpireIdle wrapper keeps its no-error return shape for offline callers.
func (p *Power) ExpireIdleContext(ctx context.Context, now time.Time, a GuestActivity) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d := IdleDuration(p.profile.Preferences.IdleMinutes)
	if p.state != "running" || a.busy() || d <= 0 || now.Sub(p.lastUse) < d {
		return nil, nil
	}
	return p.StopContext(ctx, a)
}

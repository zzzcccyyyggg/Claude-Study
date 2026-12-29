package station

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
	"wscompute/proto"
)

func testProfile() (DesktopProfile, proto.StationStatus) {
	h := HostFacts{MemoryMB: 16384, CPUCount: 8, DiskBytes: 10*gib + 1, FreeBytes: 53 * gib, HasDisk: true}
	return DesktopProfile{Host: h, Region: proto.WorkspaceRegion{Timezone: "Asia/Shanghai", Locale: "zh_CN.UTF-8"}}, proto.StationStatus{VMState: "off", Tiers: []string{"native"}, Workload: &proto.Workload{MaxJobs: 4, CPUPercent: 80, MemoryMB: 4096}}
}

func TestVMResourceView(t *testing.T) {
	profile, s := testProfile()
	p := NewPower(profile, s, time.Now())
	v := p.View(GuestActivity{})
	if v.MemoryMB != 2048 || v.MaxMemoryMB != 3584 || v.IdleMinutes != 10 || v.DesktopGeometry != "1600x900" || v.DesktopDPI != "120" || v.MinDiskGB != 11 || v.MaxDiskGB != 58 || v.DiskGB != 30 || !v.CanClear || v.CPUs != 0 {
		t.Fatal(v)
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if json.Unmarshal(data, &fields) != nil || fields["state"] != "off" || fields["memory_mb"] != float64(2048) || fields["VMResourceState"] != nil {
		t.Fatal(string(data))
	}
	for _, c := range []struct{ limit, guest int }{{512, 0}, {1520, 1008}, {1536, 1024}, {3073, 1536}, {12288, 4096}} {
		r := (Settings{MemoryMB: c.limit}).VMResources(profile.Host, VMResourcePatch{})
		if r.MemoryMB != c.guest {
			t.Fatal(c, r)
		}
	}
	h := profile.Host
	h.DiskBytes = 0
	h.FreeBytes = 1 << 62
	if v := (Settings{}).VMResources(h, VMResourcePatch{}); v.MaxDiskGB != 65536 || v.MinDiskGB != 10 {
		t.Fatal(v)
	}
}

func TestAtomicVMSettings(t *testing.T) {
	profile, s := testProfile()
	now := time.Unix(10, 0)
	p := NewPower(profile, s, now)
	for _, q := range []VMResourcePatch{{}, {MemoryMB: copyValue(1023)}, {MemoryMB: copyValue(3585)},
		{DiskGB: copyValue(10)}, {DiskGB: copyValue(59)}, {DesktopGeometry: copyValue("other")},
		{DesktopDPI: copyValue("96"), IdleMinutes: copyValue(1)}, {DesktopDPI: copyValue("150")}} {
		if p.Save(q, GuestActivity{}) == nil || p.profile.Preferences != (VMResourcePatch{}) {
			t.Fatal("partial or invalid commit", q)
		}
	}
	pre := p.View(GuestActivity{})
	pre.State = "starting"
	if _, err := (VMResourcePatch{}).ApplyPatch(VMResourcePatch{DiskGB: copyValue(11)}, pre); err == nil {
		t.Fatal("disk update while starting")
	}
	if _, err := p.Ensure(now); err != nil {
		t.Fatal(err)
	}
	n := 3072
	patch := VMResourcePatch{MemoryMB: &n, IdleMinutes: copyValue(0), DesktopGeometry: copyValue("1920x1080"), DesktopDPI: copyValue("144"), DiskGB: copyValue(58)}
	if err := p.Save(patch, GuestActivity{}); err != nil {
		t.Fatal(err)
	}
	n = 1024
	v := p.View(GuestActivity{Jobs: 1})
	if v.MemoryMB != 3072 || v.RunningMemoryMB != 2048 || v.CPUs != 6 || v.Jobs != 1 || !v.CanRestart || v.IdleMinutes != 0 {
		t.Fatal(v)
	}
	if x := p.ExpireIdle(now.Add(24*time.Hour), GuestActivity{}); len(x) != 0 {
		t.Fatal(x)
	}
	if _, err := p.Stop(GuestActivity{}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Ensure(now); err != nil || p.ReservedMB() != 3584 {
		t.Fatal(p, err)
	}
}

func TestPowerStateAndBudget(t *testing.T) {
	profile, s := testProfile()
	now := time.Unix(10, 0)
	p := NewPower(profile, s, now)
	states, err := p.Ensure(now)
	if err != nil || !slices.Equal(states, []string{"starting", "running"}) || p.ReservedMB() != 2560 || p.Budget(0) != (Budget{4, 20, 384}) {
		t.Fatal(states, err, p)
	}
	if x, err := p.Ensure(now); err != nil || len(x) > 0 {
		t.Fatal(x, err)
	}
	if x, err := p.SetRegion(now, proto.WorkspaceRegion{Timezone: "UTC", Locale: "en_US"}); err != nil || !slices.Equal(x, []string{"configuring", "running"}) {
		t.Fatal(x, err)
	}
	at := now.Add(10 * time.Minute)
	for _, a := range []GuestActivity{{Jobs: 1}, {Copies: 1}, {Ports: 1}} {
		if x, err := p.Stop(a); len(x) > 0 || err == nil {
			t.Fatal("busy stop", x, err)
		}
		if len(p.ExpireIdle(at, a)) != 0 {
			t.Fatal("active guest expired", a)
		}
	}
	if len(p.ExpireIdle(at.Add(-1), GuestActivity{})) != 0 {
		t.Fatal("early stop")
	}
	if x := p.ExpireIdle(at, GuestActivity{}); !slices.Equal(x, []string{"stopping", "off"}) || p.ReservedMB() != 0 || p.Budget(0).PerTaskMB != 1024 {
		t.Fatal(x, p)
	}
	if x, err := p.Stop(GuestActivity{}); err != nil || len(x) != 0 {
		t.Fatal(x, err)
	}
}

func TestAutomaticBootRefusals(t *testing.T) {
	for _, reason := range []string{"paused", "no tier", "region", "memory", "stopping", "error"} {
		profile, s := testProfile()
		switch reason {
		case "paused":
			s.Paused = true
		case "no tier":
			s.Tiers = nil
		case "region":
			profile.Region.Locale = ""
		case "memory":
			s.Workload.MemoryMB = 1024
		default:
			s.VMState = reason
		}
		p := NewPower(profile, s, time.Now())
		if x, e := p.Ensure(time.Now()); e == nil || len(x) > 0 || p.State() != s.VMState || p.ReservedMB() != 0 {
			t.Fatal(reason, x, e)
		}
	}
}

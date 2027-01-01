package workspace

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
)

const installedFeatures = "COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=2\n"

func TestInstalledProfileCanonicalForms(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"# comment only\n", ""},
		{"\tMAX_SHARED = 00\nHOST_RESERVE_MB=00000\nMAX_RUNNING=00\r\nRESERVED_PORTS= \r\n",
			"MAX_RUNNING=0\nMAX_SHARED=0\nHOST_RESERVE_MB=0\nRESERVED_PORTS=\n"},
		{"MAX_RUNNING=99\nMAX_SHARED=8\nHOST_RESERVE_MB=65536\n",
			"MAX_RUNNING=99\nMAX_SHARED=8\nHOST_RESERVE_MB=65536\n"},
		{"RESERVED_PORTS=6775, 6768\nRESERVED_PORTS=6769,6775\n", "RESERVED_PORTS=6768,6769,6775\n"},
		{"RESERVED_PORTS=6768,6769,6770,6771,6772,6773,6774,6775", "RESERVED_PORTS=6768,6769,6770,6771,6772,6773,6774,6775\n"},
	} {
		m := New()
		raw := []byte(installedFeatures + tc.source)
		f, err := m.LoadInstalledProfile(raw)
		if err != nil || string(f.LimitsText()) != installedFeatures+tc.want || !bytes.Equal(m.NativeLimits(), f.LimitsText()) {
			t.Fatal(tc.source, string(m.NativeLimits()), err)
		}
		if v, e := parseInstalledProfile(m.NativeLimits()); e != nil || f != v {
			t.Fatal("roundtrip", tc.source, e)
		}
		if tc.want != "" {
			if _, e := ParseHostProfile(raw); e == nil {
				t.Fatal("legacy reader accepted extra keys")
			}
		}
	}
}

func TestInstalledProfileInvalidValues(t *testing.T) {
	m := New()
	if _, e := m.LoadInstalledProfile([]byte(installedFeatures + "MAX_RUNNING=2\nRESERVED_PORTS=6771\n")); e != nil {
		t.Fatal(e)
	}
	old := m.HostProfile()
	for _, bad := range []string{
		"MAX_RUNNING=7\nMAX_RUNNING=7", "MAX_RUNNING=1\nMAX_RUNNING=8", "MAX_RUNNING=100", "MAX_RUNNING=", "MAX_RUNNING=+1",
		"MAX_SHARED=9", "MAX_SHARED=2\r\n", "HOST_RESERVE_MB=2048\r\n", "MAX_SHARED=-1", "MAX_SHARED=１", "MAX_SHARED=8\nMAX_SHARED=0", "MAX_SHARED = 2 # ok",
		"HOST_RESERVE_MB=-1", "HOST_RESERVE_MB=65537", "HOST_RESERVE_MB=000000", "HOST_RESERVE_MB=1\nHOST_RESERVE_MB=2",
		"RESERVED_PORTS", "RESERVED_PORTS=6767", "RESERVED_PORTS=6769,", "RESERVED_PORTS=6768,,6775",
		"RESERVED_PORTS=7768", "RESERVED_PORTS=6770,7770", "RESERVED_PORTS=6770\nRESERVED_PORTS=7769",
		"MAX_RUNNING=2\nOTHER=0", "COMM=private\x00", "MAX_SHARED=3\nCOMPUTE=native", "COMPUTE=script,task\nMAX_RUNNING=8",
		"MAX_RUNNING=0\n#" + strings.Repeat("x", 4096), "HOST_RESERVE_MB=0\n#\xff",
	} {
		if _, err := m.LoadInstalledProfile([]byte(installedFeatures + bad)); err == nil || m.HostProfile() != old || m.limits.MaxRunning != 2 || !slices.Equal(m.limits.ReservedPorts, []int{6771}) {
			t.Fatalf("accepted invalid profile or changed previous choices: %.48q", bad)
		}
	}
}

func TestInstalledProfileAdmission(t *testing.T) {
	m := New()
	_, err := m.LoadInstalledProfile([]byte(installedFeatures + "MAX_RUNNING=1\nMAX_SHARED=0\nHOST_RESERVE_MB=4096\nRESERVED_PORTS=6768,6770\n"))
	if err != nil {
		t.Fatal(err)
	}
	first, err := m.Create(CreateRequest{})
	if err != nil || first.Port != 6769 || m.Start(first.ID) != nil {
		t.Fatal(first.Port, err)
	}
	second, err := m.Create(CreateRequest{})
	if err != nil || second.Port != 6771 || !errors.Is(m.Start(second.ID), ErrCapacity) {
		t.Fatal("max running", second.Port, err)
	}
	comm, err := m.Create(CreateRequest{Role: Comm, Target: first.ID})
	if err != nil || !errors.Is(m.Start(comm.ID), ErrCapacity) {
		t.Fatal("max shared", err)
	}
	if _, err = m.Create(CreateRequest{MemoryMB: 12289}); err == nil {
		t.Fatal("ignored reserve")
	}
	next, err := m.ParseRefreshProfile([]byte("COMM=private\nCOMPUTE=off\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.RefreshHostProfile(next, nil); err != nil || !strings.HasSuffix(string(m.NativeLimits()), "HOST_RESERVE_MB=4096\nRESERVED_PORTS=6768,6770\n") {
		t.Fatal("lost allocation policy", err)
	}
	if _, err = m.ParseRefreshProfile([]byte(installedFeatures + "MAX_RUNNING=0")); err == nil {
		t.Fatal("compatibility pass silently changed admission")
	}
	if _, err = m.ParseRefreshProfile(m.NativeLimits()); err != nil {
		t.Fatal("rejected own profile")
	}
}

func TestInstalledProfilePortGroup(t *testing.T) {
	m := New()
	if _, err := m.LoadInstalledProfile([]byte(installedFeatures + "MAX_RUNNING=1\nRESERVED_PORTS=6768")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.MigratePortGroup([]byte(`{"portGroup":1,"reservedPorts":[7770,7768]}`)); err != nil {
		t.Fatal(err)
	}
	if got := string(m.NativeLimits()); got != installedFeatures+"MAX_RUNNING=1\nRESERVED_PORTS=7768,7770\n" {
		t.Fatal(got)
	}
	u, err := m.Create(CreateRequest{})
	if err != nil || u.Port != 7769 {
		t.Fatal("port migration", u.Port, err)
	}
	if _, err = m.MigratePortGroup([]byte(`{"portGroup":1,"reservedPorts":[]}`)); err != nil || !strings.HasSuffix(string(m.NativeLimits()), "RESERVED_PORTS=\n") {
		t.Fatal("failed to clear ports", err)
	}
}

func TestInstalledProfileZeroValues(t *testing.T) {
	m := New()
	if _, err := m.LoadInstalledProfile([]byte("MAX_RUNNING=0\nMAX_SHARED=0\nHOST_RESERVE_MB=0\n")); err != nil {
		t.Fatal(err)
	}
	work, err := m.Create(CreateRequest{MemoryMB: 16384})
	if err != nil || !errors.Is(m.Start(work.ID), ErrCapacity) || m.limits.ReservedMB != 0 {
		t.Fatal("zero interpreted as default", err)
	}
	if f := m.HostProfile(); f.Compute || !f.CommValid || !f.Private || !f.Group {
		t.Fatal("wrong feature defaults", f)
	}
}

func TestInstalledProfileReload(t *testing.T) {
	m := New()
	raw := []byte(installedFeatures + "MAX_RUNNING=99\nMAX_SHARED=0\nRESERVED_PORTS=6768\n")
	first, err := m.LoadInstalledProfile(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.LoadInstalledProfile(raw); err != nil {
		t.Fatal("idempotent reload", err)
	}
	if x, err := m.HostInventory(); err != nil || x.Capacity.MaxRunning == nil || *x.Capacity.MaxRunning != 99 || m.limits.MaxRunning != 8 {
		t.Error("reported configured capacity", err)
	}
	for _, load := range []func([]byte) (HostProfile, error){m.LoadInstalledProfile, m.LoadHostProfile} {
		if _, e := load([]byte(installedFeatures)); e == nil || m.HostProfile() != first || !bytes.Equal(raw, m.NativeLimits()) {
			t.Fatal("dropped allocation profile on second load")
		}
	}
}

func TestInstalledProfilePortHistory(t *testing.T) {
	rows := nativeFixture()
	delete(rows, "ws02")
	rows["ws07"]["state"] = "stopped"
	rows["ws08"]["state"] = "destroyed"
	m, err := LoadNativeState(nativeInput(t, rows))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.LoadInstalledProfile([]byte(installedFeatures)); err != nil {
		t.Fatal(err)
	}
	if _, err = m.MigratePortGroup([]byte(`{"portGroup":2,"reservedPorts":[8768,8775]}`)); err != nil {
		t.Fatal(err)
	}
	raw, e := m.NativeState()
	if e != nil {
		t.Fatal(e)
	}
	if got := string(m.NativeLimits()); got != installedFeatures+"RESERVED_PORTS=8768,8775\n" {
		t.Error("lost initial reservation", got)
	}
	again, e := LoadNativeState(raw)
	if e != nil || again.PortGroup() != 2 {
		t.Fatal("retired record changed active group", e)
	}
	if _, e = again.LoadInstalledProfile(m.NativeLimits()); e != nil {
		t.Fatal(e)
	}
	if u, e := again.Create(CreateRequest{}); e != nil || u.Port != 8769 {
		t.Fatal("lost reservation", u.Port, e)
	}
	old, e := LoadNativeStateV38(raw)
	if e != nil || old.PortGroup() != 0 {
		t.Fatal("legacy group", e)
	}
}

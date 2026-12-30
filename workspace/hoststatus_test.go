package workspace

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func statusFixture(t *testing.T, s HostStatusSnapshot, rs []Record) HostStatusReport {
	t.Helper()
	got, err := SummarizeHostStatus(s, rs)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestHostStatusCheckOrder(t *testing.T) {
	ready := ReadyHostStatusSnapshot()
	fields := []string{"os", "pam", "sshQuiet", "ipForward", "routeLocalnet", "userns", "dnsFile", "runtime", "firewall"}
	for mask := 0; mask < 1<<len(fields); mask++ {
		s := ready
		var missing = []string{}
		for i, key := range fields {
			if mask&(1<<i) == 0 {
				continue
			}
			missing = append(missing, key)
			switch key {
			case "os":
				s.OSRelease = ""
			case "pam":
				s.PAMInstalled = false
			case "sshQuiet":
				s.SSHDOK = false
			case "ipForward":
				s.IPForward = ""
			case "routeLocalnet":
				s.RouteLocalnetDefault = "1"
			case "userns":
				s.UserNS = "1"
			case "dnsFile":
				s.DNSFile = nil
			case "runtime":
				s.Runtime = false
			case "firewall":
				s.FirewallOK = false
			}
		}
		r := statusFixture(t, s, nil)
		if r.Prepared != (mask == 0) || !reflect.DeepEqual(missing, r.Missing) || len(r.Checks) != 9 {
			t.Fatalf("%d: %+v", mask, r)
		}
		for _, key := range fields {
			test := r.Checks[key]
			if test.OK == slices.Contains(missing, key) || test.Detail == "" {
				t.Fatal(mask, key, test)
			}
		}
	}
}

func TestHostStatusChecksAndRedaction(t *testing.T) {
	s := ReadyHostStatusSnapshot()
	s.OSRelease = "ID=other\x1cID=ubuntu\rVERSION_ID='26.04'"
	s.SSHD = "port 00022\nport 22\nport 9\nPORT １２\nport +13\nPort\t88\nLogLevel quiet\nPrintLastLog no\nignored TEST_MARKER"
	s.PAMSSHD = "# pam_systemd.so\npam_clear_rhost.so # TEST_MARKER"
	s.Firewall += "\nTEST_MARKER"
	s.UserNS = " \x1f0\t"
	r := statusFixture(t, s, nil)
	if !r.Prepared || r.Checks["os"].Detail != "Ubuntu 26.04（实验性）、x86_64" || !slices.Equal(r.SSHPorts, []int{9, 12, 22}) {
		t.Fatal(r)
	}
	s.PAMSSHD += "\n@include common-session # comment"
	s.SSHD += "\nloglevel quiet"
	s.Machine = "other"
	s.Firewall = strings.Replace(s.Firewall, hostFirewallMarkers[1], "TEST_MARKER", 1)
	bad := "nameserver lab-private4-TEST_MARKER"
	s.DNSFile = &bad
	r = statusFixture(t, s, nil)
	if !slices.Equal(r.Missing, []string{"os", "pam", "sshQuiet", "dnsFile", "firewall"}) ||
		r.Checks["os"].Detail != "架构不是 x86_64" || !strings.Contains(r.Checks["pam"].Detail, "无法确认先后") ||
		!strings.Contains(r.Checks["firewall"].Detail, "缺少") {
		t.Fatal(r)
	}
	raw, e := json.Marshal(r)
	if e != nil || bytes.Contains(raw, []byte("TEST_MARKER")) {
		t.Fatal(e, string(raw))
	}
	s.SSHDOK = false
	s.PAMSSHD = "pam_systemd.so\npam_clear_rhost.so"
	r = statusFixture(t, s, nil)
	if r.SSHPorts == nil || len(r.SSHPorts) != 0 || !strings.Contains(r.Checks["pam"].Detail, "必须写在") {
		t.Fatal(r)
	}
}

func TestHostStatusAdvisoryAndUnavailable(t *testing.T) {
	s := ReadyHostStatusSnapshot()
	s.Limits = "COMM=private\nCOMPUTE=task,script\nCOMPUTE_STATIONS=2\nMAX_SHARED=9\nHOST_RESERVE_MB=oops\nRESERVED_PORTS=6768,6768"
	s.Running = "ws01.service\nws02.service\nws01.service\n"
	s.CPUCores = 8
	s.MemInfo = "MemTotal: 16777216 kB\nMemAvailable: 1048576 kB\n"
	s.Disk = &HostCleanRoot{FreeMB: 0, TotalMB: 9000}
	s.Installed = "xfce4\t0\tii\n"
	s.ChromeFiles = []string{"google-chrome-stable_x_amd64.deb"}
	s.Proxy = []ProxySample{{Label: "lab-env", Regular: true, Text: "https_proxy=localhost"}}
	s.DefaultWasSet = true
	records := []Record{{ID: "ws01", Role: Comm, State: "running"}, {ID: "ws02", Role: Work, State: "failed", MemoryMB: 2048}}
	got := statusFixture(t, s, records)
	if !got.Prepared || got.MihomoDefault == nil || !*got.MihomoDefault || got.Capacity.MaxShared != nil || got.Capacity.MemAllocatableMB != nil ||
		got.Capacity.SharedRunning != 1 || got.Capacity.Running != 1 || *got.Capacity.MemCommittedMB != 2048 || *got.Capacity.MemAvailableMB != 1024 ||
		!slices.Equal(got.Capacity.ReservedPorts, []int{6768}) || *got.Disk.FreeMB != 0 || got.Disk.ThresholdMB != 4000 ||
		!got.Features.Private || got.Features.Group || got.Features.Compute.Stations != 2 || !slices.Equal(got.Features.Compute.Tiers, []string{"task", "script"}) ||
		!got.DesktopPackages.ChromeDeb || !slices.Equal(got.DesktopPackages.VersionProblems, []string{"xfce4"}) ||
		got.CommPackages.BridgeInstalled != nil || !strings.Contains(got.CommPackages.Problem, "没有通讯区软件清单") ||
		!slices.Equal(got.HostProxy.Files, []string{"lab-env"}) {
		t.Fatal(got)
	}
	s.Disk.FreeMB = 50
	if *got.Disk.FreeMB != 0 {
		t.Fatal("disk observation changed retroactively")
	}
	s.CatalogError = true
	s.StoreError = true
	s.Disk = nil
	s.CommSpec = "{}"
	r := statusFixture(t, s, records)
	if !r.Prepared || r.MihomoDefault != nil || r.Disk.FreeMB != nil || r.Capacity.Running != 2 || r.Capacity.SharedRunning != 0 ||
		r.Capacity.MemCommittedMB != nil || !strings.Contains(r.CommPackages.Problem, "清单不对") {
		t.Fatal(r)
	}
	s.Disk = &HostCleanRoot{FreeMB: 5, TotalMB: 4}
	if _, e := SummarizeHostStatus(s, records); e != ErrInvalid {
		t.Fatal(e)
	}
}

func TestHostStatusManager(t *testing.T) {
	for _, m := range []*Manager{New(), NewWithVMFiles()} {
		w, err := m.Create(CreateRequest{})
		if err != nil {
			t.Fatal(err)
		}
		c, err := m.Create(CreateRequest{Role: Comm, Target: w.ID})
		if err != nil || m.Start(c.ID) != nil {
			t.Fatal(err)
		}
		before := m.List()
		inv, e := m.HostInventory()
		if e != nil {
			t.Fatal(e)
		}
		got, e := m.HostStatus()
		if e != nil || !got.Prepared || !reflect.DeepEqual(inv, got.InventoryReport) || !reflect.DeepEqual(before, m.List()) {
			t.Fatal(got, e)
		}
		st, e := m.ComputeStatus(w.ID)
		if e != nil || !slices.Equal(got.Features.Compute.Tiers, st.Server) || got.Features.Compute.Stations != st.MaxStations {
			t.Fatal(st, e)
		}
		got.Features.Compute.Tiers[0] = "other"
		again, e := m.HostStatus()
		if e != nil || again.Features.Compute.Tiers[0] != "task" {
			t.Fatal(again, e)
		}
	}
	m := New()
	if _, err := m.LoadHostProfile([]byte("COMM=bad\nCOMPUTE=off\nCOMPUTE_STATIONS=2")); err != nil {
		t.Fatal(err)
	}
	got, e := m.HostStatus()
	if e != nil || !got.Prepared || got.Features.Valid || got.Features.Comm || got.Features.Compute.Enabled ||
		got.Features.Compute.Tiers == nil || len(got.Features.Compute.Tiers) != 0 || got.Features.Compute.Stations != 2 {
		t.Fatal(got, e)
	}
}

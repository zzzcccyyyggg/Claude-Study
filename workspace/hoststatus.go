package workspace

import (
	"reflect"
	"strings"
)

// HostStatusSnapshot contains observations, not instructions. All names,
// service reports and input documents are supplied by the offline caller.
type HostStatusSnapshot struct {
	InventorySnapshot
	Inventory *InventorySource `json:"inventory,omitempty"`

	OSRelease            string         `json:"osRelease"`
	Machine              string         `json:"machine"`
	PAMInstalled         bool           `json:"pamInstalled"`
	PAMSSHD              string         `json:"pamSSHD"`
	SSHDOK               bool           `json:"sshdOK"`
	SSHD                 string         `json:"sshd"`
	IPForward            string         `json:"ipForward"`
	RouteLocalnetAll     string         `json:"routeLocalnetAll"`
	RouteLocalnetDefault string         `json:"routeLocalnetDefault"`
	UserNS               string         `json:"userns"`
	DNSFile              *string        `json:"dnsFile"`
	Runtime              bool           `json:"runtime"`
	FirewallOK           bool           `json:"firewallOK"`
	Firewall             string         `json:"firewall"`
	Installed            string         `json:"installed"`
	ChromeFiles          []string       `json:"chromeFiles"`
	CommSpec             string         `json:"commSpec"`
	Cached               []string       `json:"cached"`
	BridgeInstalled      bool           `json:"bridgeInstalled"`
	Proxy                []ProxySample  `json:"proxy"`
	Disk                 *HostCleanRoot `json:"disk"`
	DefaultEgress        bool           `json:"defaultEgress"`
	DefaultWasSet        bool           `json:"defaultWasSet"`
	CatalogError         bool           `json:"catalogError"`
	StoreError           bool           `json:"storeError"`
}

type HostStatusCheck struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type HostStatusDesktopPackages struct {
	PackagesMissing []string `json:"packagesMissing"`
	VersionProblems []string `json:"versionProblems"`
	ChromeDeb       bool     `json:"chromeDeb"`
	Ready           bool     `json:"ready"`
}
type HostStatusCommPackages struct {
	Ready           bool     `json:"ready"`
	Missing         []string `json:"missing"`
	WechatVersion   *string  `json:"wechatVersion"`
	BridgeInstalled *bool    `json:"bridgeInstalled,omitempty"`
	Problem         string   `json:"problem,omitempty"`
}
type HostStatusCompute struct {
	ComputeFeatures
	Stations int `json:"stations"`
}
type HostStatusFeatures struct {
	CommFeatures
	Compute HostStatusCompute `json:"compute"`
}
type HostStatusReport struct {
	InventoryReport
	Prepared        bool                       `json:"prepared"`
	MihomoDefault   *bool                      `json:"mihomoDefault"`
	Checks          map[string]HostStatusCheck `json:"checks"`
	Missing         []string                   `json:"missing"`
	DiskQuota       string                     `json:"diskQuota"`
	DesktopPackages HostStatusDesktopPackages  `json:"desktopPackages"`
	CommPackages    HostStatusCommPackages     `json:"commPackages"`
	HostProxy       ProxyCheck                 `json:"hostProxy"`
	SSHPorts        []int                      `json:"sshPorts"`
	Disk            HostCleanDisk              `json:"disk"`
	Features        HostStatusFeatures         `json:"features"`
}

// ReadyHostStatusSnapshot is an explicitly synthetic baseline. The package
// cache, disk and store remain independent of the nine readiness checks.
func ReadyHostStatusSnapshot() HostStatusSnapshot {
	dns := "nameserver lab-public4-default-a\nnameserver lab-public4-default-b\n"
	return HostStatusSnapshot{
		OSRelease: "ID=ubuntu\nVERSION_ID=\"22.04\"\n", Machine: "x86_64",
		PAMInstalled: true, PAMSSHD: "pam_clear_rhost.so\npam_systemd.so",
		SSHDOK: true, SSHD: "port 22\nloglevel SILENT\nprintlastlog no\n",
		IPForward: "1", RouteLocalnetAll: "0", RouteLocalnetDefault: "0",
		DNSFile: &dns, Runtime: true, FirewallOK: true, Firewall: strings.Join(hostFirewallMarkers[:], "\n"),
	}
}

// SummarizeHostStatus does not run commands, read host files or install
// packages. A nil records slice represents an unavailable state store.
func SummarizeHostStatus(s HostStatusSnapshot, records []Record) (HostStatusReport, error) {
	if s.StoreError {
		records = nil
	}
	if s.Inventory != nil {
		if !reflect.ValueOf(s.InventorySnapshot).IsZero() {
			return HostStatusReport{}, ErrInvalid
		}
		inv, err := s.Inventory.collect(records)
		if err != nil {
			return HostStatusReport{}, err
		}
		return statusWithInventory(s, inv, ParseHostFeatures(inventoryFileText(s.Inventory.Limits)))
	}
	inv, err := SummarizeInventory(s.InventorySnapshot, records)
	if err != nil {
		return HostStatusReport{}, err
	}
	return statusWithInventory(s, inv, ParseHostFeatures(s.Limits))
}

// HostStatus projects the manager's existing synthetic inventory. Use the
// actual laboratory tier set, including the separate ephemeral VM opt-in.
// A feature text round trip would lose the validity of malformed settings.
func (m *Manager) HostStatus() (HostStatusReport, error) {
	inv, err := m.HostInventory()
	if err != nil {
		return HostStatusReport{}, err
	}
	m.mu.RLock()
	p, c := m.profile, m.features
	tiers := []string{}
	if p.Compute {
		tiers = m.stationTiers()
	}
	m.mu.RUnlock()
	features := HostFeatures{
		Comm:        CommFeatures{Comm: c.Comm, Private: c.Private, Group: c.Group, Valid: p.CommValid},
		Compute:     ComputeFeatures{Enabled: p.Compute, Valid: p.ComputeValid, Tiers: tiers},
		MaxStations: p.MaxStations,
	}
	return statusWithInventory(ReadyHostStatusSnapshot(), inv, features)
}

func statusWithInventory(s HostStatusSnapshot, inv InventoryReport, features HostFeatures) (HostStatusReport, error) {
	out := HostStatusReport{
		InventoryReport: inv, DiskQuota: "未限制", Missing: []string{}, Checks: make(map[string]HostStatusCheck, 9),
		Disk: HostCleanDisk{ThresholdMB: cleanThreshold}, HostProxy: CheckHostProxy(s.Proxy),
		Features: HostStatusFeatures{features.Comm, HostStatusCompute{features.Compute, features.MaxStations}},
	}
	if d := s.Disk; d != nil {
		if d.FreeMB < 0 || d.TotalMB < d.FreeMB {
			return HostStatusReport{}, ErrInvalid
		}
		free, total := d.FreeMB, d.TotalMB
		out.Disk.FreeMB, out.Disk.TotalMB = &free, &total
	}
	if !s.CatalogError {
		managed := s.DefaultEgress || s.DefaultWasSet
		out.MihomoDefault = &managed
	}
	platform := s.platformStatus()
	out.collectChecks(s, platform)
	desktop := CheckHostPackages(HostPackageRequest{Version: platform.Version, Installed: s.Installed, ChromeFiles: s.ChromeFiles})
	out.DesktopPackages = HostStatusDesktopPackages{desktop.PackagesMissing, desktop.VersionProblems, desktop.ChromeDeb, desktop.Ready}
	spec, specErr := ParseCommSpec([]byte(s.CommSpec))
	out.CommPackages = commSpecStatus(spec, specErr, commFileSet(s.Cached), s.BridgeInstalled)
	return out, nil
}

// Metadata only. Planning an upload is a separate operation. In particular,
// a missing wheel must not suppress later missing items in the status reply.
func commSpecStatus(spec CommSpec, err error, cached map[string]bool, bridge bool) HostStatusCommPackages {
	out := HostStatusCommPackages{Missing: []string{}}
	switch err {
	case nil:
		out.Missing = missingCommFiles(spec.items(), cached)
		out.WechatVersion = &spec.Wechat.Version
		out.BridgeInstalled = &bridge
		out.Ready = len(out.Missing) == 0 && bridge
	case ErrCommSpecMissing:
		out.Problem = "没有通讯区软件清单（这台服务器装的 workspace-ctl 不支持通讯区）"
	default:
		out.Problem = "通讯区软件清单不对（重新安装 workspace-ctl）"
	}
	return out
}

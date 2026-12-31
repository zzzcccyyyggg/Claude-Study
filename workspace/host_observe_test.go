package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeObservedFile(t *testing.T, root, rel, value string, mode os.FileMode) {
	t.Helper()
	name := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(value), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, mode); err != nil {
		t.Fatal(err)
	}
}

func TestObserveHostStatusReadsOnlyExplicitRoot(t *testing.T) {
	root := t.TempDir()
	writeObservedFile(t, root, "etc/os-release", "ID=ubuntu\nVERSION_ID=\"22.04\"\n", 0644)
	writeObservedFile(t, root, "etc/pam.d/sshd", "pam_clear_rhost.so\npam_systemd.so\n", 0644)
	writeObservedFile(t, root, "usr/lib/security/pam_clear_rhost.so", "module", 0644)
	writeObservedFile(t, root, "etc/ssh/sshd_config", "Port 22\nLogLevel quiet\nPrintLastLog no\n", 0644)
	writeObservedFile(t, root, "proc/sys/net/ipv4/ip_forward", "1\n", 0644)
	writeObservedFile(t, root, "proc/sys/net/ipv4/conf/all/route_localnet", "0\n", 0644)
	writeObservedFile(t, root, "proc/sys/net/ipv4/conf/default/route_localnet", "0\n", 0644)
	writeObservedFile(t, root, "proc/sys/kernel/unprivileged_userns_clone", "0\n", 0644)
	writeObservedFile(t, root, "etc/resolv.conf", "nameserver 1.1.1.1\nnameserver 8.8.8.8\n", 0644)
	writeObservedFile(t, root, "usr/bin/orca-ide", "#!/bin/sh\n", 0755)
	writeObservedFile(t, root, "etc/nftables.conf", "chain input {\nchain forward {\niifname \"veth-ws*\" drop\niifname \"veth-ws*\" oifname \"veth-ws*\" drop\n}\n", 0644)
	writeObservedFile(t, root, "etc/passwd", "root:x:0:0:root:/root:/bin/sh\nws01:x:6101:6101::/home/ws01:/bin/sh\n", 0644)
	writeObservedFile(t, root, "proc/meminfo", "MemTotal: 8388608 kB\nMemAvailable: 4194304 kB\n", 0644)
	writeObservedFile(t, root, "proc/cpuinfo", "processor\t: 0\nprocessor\t: 1\n", 0644)
	writeObservedFile(t, root, "etc/workspace-mgr/limits.conf", "PORT_GROUP=1\nMAX_RUNNING=2\nMAX_SHARED=1\nHOST_RESERVE_MB=768\nRESERVED_PORTS=7768\n", 0644)
	writeObservedFile(t, root, "etc/systemd/system/ws01.service", "[Service]\nExecStart=/bin/true\n", 0644)
	writeObservedFile(t, root, "run/systemd/system/ws01.service", "", 0644)
	if err := os.MkdirAll(filepath.Join(root, "usr", "local", "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	writeObservedFile(t, root, "usr/local/bin/wxbridge", "bridge", 0755)

	s, err := ObserveHostStatus(root)
	if err != nil {
		t.Fatal(err)
	}
	if s.PortGroup != 1 || s.CPUCores != 2 || !s.PAMInstalled || !s.SSHDOK || !s.Runtime || !s.FirewallOK || !s.BridgeInstalled {
		t.Fatalf("snapshot = %+v", s)
	}
	if s.DNSFile == nil || !strings.Contains(*s.DNSFile, "1.1.1.1") || !strings.Contains(s.Running, "ws01.service") || len(s.Declarations) != 1 {
		t.Fatalf("snapshot fields = %+v", s)
	}
	if runtime.GOOS != "windows" && s.Machine != "x86_64" && s.Machine != "aarch64" {
		t.Fatalf("machine = %q", s.Machine)
	}
	// The observer must not modify an explicit root. A second read sees the
	// same bytes and does not create a state, account or service file.
	before, err := os.ReadFile(filepath.Join(root, "etc", "os-release"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ObserveHostStatus(root); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(root, "etc", "os-release"))
	if err != nil || string(before) != string(after) {
		t.Fatalf("root changed: %v", err)
	}
}

func TestObserveHostStatusMissingFilesRemainObservations(t *testing.T) {
	root := t.TempDir()
	s, err := ObserveHostStatus(root)
	if err != nil {
		t.Fatal(err)
	}
	if s.OSRelease != "" || s.DNSFile != nil || s.Runtime || s.FirewallOK || s.SSHDOK || s.PAMInstalled {
		t.Fatalf("missing files were treated as ready: %+v", s)
	}
	if report, err := SummarizeHostStatus(s, nil); err != nil || report.Prepared {
		t.Fatalf("report = %+v, err = %v", report, err)
	}
}

func TestObserveHostStatusRejectsImplicitOrInvalidRoots(t *testing.T) {
	if _, err := ObserveHostStatus("."); err != ErrInvalid {
		t.Fatalf("relative root err = %v", err)
	}
	if _, err := ObserveHostStatus(filepath.Join(t.TempDir(), "missing")); err != ErrInvalid {
		t.Fatalf("missing root err = %v", err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ObserveHostStatus(file); err != ErrInvalid {
		t.Fatalf("file root err = %v", err)
	}
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "etc", "os-release")
	if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := ObserveHostStatus(root); err != ErrInvalid {
		t.Fatalf("descendant symlink err = %v", err)
	}
}

func TestReadObservedFileRejectsFinalSymlinkAndDirectory(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "etc", "os-release")
	if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := readObservedFile(root, "etc/os-release"); err != ErrInvalid {
		t.Fatalf("final symlink err = %v", err)
	}
	dir := filepath.Join(root, "etc", "directory")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := readObservedFile(root, "etc/directory"); err != ErrInvalid {
		t.Fatalf("directory err = %v", err)
	}
}

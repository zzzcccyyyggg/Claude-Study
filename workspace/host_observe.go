package workspace

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// ObserveHostStatus reads a caller-selected filesystem root and returns only
// observations used by SummarizeHostStatus. It never executes a command,
// follows a service manager, changes an account, or writes a host file. The
// root must be explicit so a caller cannot accidentally turn an offline plan
// into an implicit read of the current machine.
func ObserveHostStatus(root string) (HostStatusSnapshot, error) {
	root = filepath.Clean(root)
	if root == "." || root == "" || !filepath.IsAbs(root) || strings.ContainsRune(root, '\x00') {
		return HostStatusSnapshot{}, ErrInvalid
	}
	st, err := os.Lstat(root)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return HostStatusSnapshot{}, ErrInvalid
	}

	read := func(rel string) ([]byte, bool, error) {
		data, err := readObservedFile(root, rel)
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		return data, true, nil
	}
	readFirst := func(paths ...string) ([]byte, bool, error) {
		for _, rel := range paths {
			data, ok, err := read(rel)
			if err != nil || ok {
				return data, ok, err
			}
		}
		return nil, false, nil
	}
	statRegular := func(rel string) (os.FileInfo, bool, error) {
		name, err := observePath(root, rel)
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		info, err := os.Lstat(name)
		if err == nil {
			return info, true, nil
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}

	var s HostStatusSnapshot
	if data, ok, err := read("etc/os-release"); err != nil {
		return HostStatusSnapshot{}, err
	} else if ok {
		s.OSRelease = string(data)
	}
	s.Machine = observeMachine()
	if data, ok, err := read("etc/pam.d/sshd"); err != nil {
		return HostStatusSnapshot{}, err
	} else if ok {
		s.PAMSSHD = string(data)
	}
	for _, rel := range []string{
		"usr/lib/security/pam_clear_rhost.so",
		"lib/security/pam_clear_rhost.so",
		"usr/lib/x86_64-linux-gnu/security/pam_clear_rhost.so",
		"usr/lib/aarch64-linux-gnu/security/pam_clear_rhost.so",
	} {
		if info, ok, err := statRegular(rel); err != nil {
			return HostStatusSnapshot{}, err
		} else if ok && info.Mode().IsRegular() {
			s.PAMInstalled = true
			break
		}
	}
	if data, ok, err := read("etc/ssh/sshd_config"); err != nil {
		return HostStatusSnapshot{}, err
	} else if ok {
		s.SSHD = string(data)
		s.SSHDOK = true
	}
	readSysctl := func(rel string) (string, error) {
		data, ok, err := read(rel)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", nil
		}
		return strings.TrimSpace(string(data)), nil
	}
	if s.IPForward, err = readSysctl("proc/sys/net/ipv4/ip_forward"); err != nil {
		return HostStatusSnapshot{}, err
	}
	if s.RouteLocalnetAll, err = readSysctl("proc/sys/net/ipv4/conf/all/route_localnet"); err != nil {
		return HostStatusSnapshot{}, err
	}
	if s.RouteLocalnetDefault, err = readSysctl("proc/sys/net/ipv4/conf/default/route_localnet"); err != nil {
		return HostStatusSnapshot{}, err
	}
	if s.UserNS, err = readSysctl("proc/sys/kernel/unprivileged_userns_clone"); err != nil {
		return HostStatusSnapshot{}, err
	}
	if data, ok, err := readFirst("etc/resolv.conf", "run/systemd/resolve/stub-resolv.conf"); err != nil {
		return HostStatusSnapshot{}, err
	} else if ok {
		value := string(data)
		s.DNSFile = &value
	}
	if info, ok, err := statRegular("usr/bin/orca-ide"); err != nil {
		return HostStatusSnapshot{}, err
	} else if ok {
		s.Runtime = info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode().Perm()&0111 != 0)
	}
	if data, ok, err := readFirst("etc/nftables.conf", "etc/nftables.d/wsiso.nft", "var/lib/workspace-ctl/firewall.nft"); err != nil {
		return HostStatusSnapshot{}, err
	} else if ok {
		s.FirewallOK = true
		s.Firewall = string(data)
	}
	if data, ok, err := readFirst("var/lib/workspace-ctl/packages.txt", "var/lib/dpkg/status"); err != nil {
		return HostStatusSnapshot{}, err
	} else if ok {
		s.Installed = string(data)
	}
	if data, ok, err := readFirst("etc/workspace-mgr/comm-packages.txt", "etc/workspace-mgr/comm-packages.json"); err != nil {
		return HostStatusSnapshot{}, err
	} else if ok {
		s.CommSpec = string(data)
	}
	if info, ok, err := statRegular("usr/local/bin/wxbridge"); err != nil {
		return HostStatusSnapshot{}, err
	} else {
		s.BridgeInstalled = ok && info.Mode().IsRegular()
	}
	cacheDir, cacheErr := observePath(root, "var/cache/workspace-mgr")
	if cacheErr == nil {
		entries, err := os.ReadDir(cacheDir)
		if err != nil {
			return HostStatusSnapshot{}, err
		}
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink == 0 {
				s.Cached = append(s.Cached, entry.Name())
			}
		}
		sort.Strings(s.Cached)
	} else if !errors.Is(cacheErr, os.ErrNotExist) {
		return HostStatusSnapshot{}, cacheErr
	}

	// The inventory is read from the same explicit root. Missing files remain
	// missing observations, so readiness reports explain what the host lacks.
	s.MemInfo, err = readString(read, "proc/meminfo")
	if err != nil {
		return HostStatusSnapshot{}, err
	}
	s.NetNS, err = readString(read, "run/netns/list")
	if err != nil {
		return HostStatusSnapshot{}, err
	}
	s.Addresses, err = readString(read, "proc/net/fib_trie")
	if err != nil {
		return HostStatusSnapshot{}, err
	}
	s.Routes, err = readString(read, "proc/net/route")
	if err != nil {
		return HostStatusSnapshot{}, err
	}
	s.Links, err = readString(read, "proc/net/dev")
	if err != nil {
		return HostStatusSnapshot{}, err
	}
	s.Listeners, err = readString(read, "proc/net/tcp")
	if err != nil {
		return HostStatusSnapshot{}, err
	}
	s.Users, err = readString(read, "etc/passwd")
	if err != nil {
		return HostStatusSnapshot{}, err
	}
	s.DirectoryUsers = s.Users
	s.Limits, err = readString(read, "etc/workspace-mgr/limits.conf")
	if err != nil {
		return HostStatusSnapshot{}, err
	}
	s.CPUCores = observeCPUCores(read)
	s.PortGroup = observePortGroup(s.Limits)
	s.Running, err = runningUnits(root)
	if err != nil {
		return HostStatusSnapshot{}, err
	}
	s.Declarations, err = declaredUnits(root)
	if err != nil {
		return HostStatusSnapshot{}, err
	}
	return s, nil
}

func readString(read func(string) ([]byte, bool, error), rel string) (string, error) {
	data, _, err := read(rel)
	return string(data), err
}

// observePath validates every existing component beneath the selected root.
// A symlink is rejected even when it is the final file, preventing a read-only
// observation from silently crossing outside the requested filesystem tree.
func observePath(root, rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) || strings.ContainsAny(rel, "\\\x00") {
		return "", ErrInvalid
	}
	rel = filepath.ToSlash(rel)
	parts := strings.Split(rel, "/")
	current := root
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", ErrInvalid
		}
		current = filepath.Join(current, filepath.FromSlash(part))
		info, err := os.Lstat(current)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return current, os.ErrNotExist
			}
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", ErrInvalid
		}
	}
	return current, nil
}

func observeMachine() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	default:
		return runtime.GOARCH
	}
}

func observeCPUCores(read func(string) ([]byte, bool, error)) int {
	data, _, err := read("proc/cpuinfo")
	if err == nil {
		count := 0
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "processor") {
				count++
			}
		}
		if count > 0 {
			return count
		}
	}
	return runtime.NumCPU()
}

func observePortGroup(limits string) int {
	for _, line := range strings.Split(limits, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && (key == "PORT_GROUP" || key == "PORTGROUP") {
			if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && n >= 0 && n <= 3 {
				return n
			}
		}
	}
	return 0
}

func runningUnits(root string) (string, error) {
	for _, rel := range []string{"run/systemd/system", "run/systemd/generator"} {
		dir, pathErr := observePath(root, rel)
		if errors.Is(pathErr, os.ErrNotExist) {
			continue
		}
		if pathErr != nil {
			return "", pathErr
		}
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		var units []string
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink == 0 && strings.HasSuffix(entry.Name(), ".service") {
				units = append(units, entry.Name())
			}
		}
		sort.Strings(units)
		if len(units) > 0 {
			return strings.Join(units, "\n") + "\n", nil
		}
	}
	return "", nil
}

func declaredUnits(root string) ([]InventoryDeclaration, error) {
	dir, pathErr := observePath(root, "etc/systemd/system")
	if errors.Is(pathErr, os.ErrNotExist) {
		return nil, nil
	}
	if pathErr != nil {
		return nil, pathErr
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]InventoryDeclaration, 0, len(entries))
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(entry.Name(), ".service") {
			continue
		}
		data, err := readObservedFile(root, "etc/systemd/system/"+entry.Name())
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("读取 systemd unit 失败")
		}
		out = append(out, InventoryDeclaration{Kind: "unit", Name: entry.Name(), Text: string(data)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// readObservedFile closes the race between path validation and opening a
// host file. A plain os.ReadFile after observePath could follow a symlink that
// replaced the validated path in between those calls. Open the file, compare
// its inode with the validated directory entry, and read through that already
// opened handle. This keeps observation inside the caller-selected root even
// when an untrusted process mutates the fixture concurrently.
func readObservedFile(root, rel string) ([]byte, error) {
	name, err := observePath(root, rel)
	if err != nil {
		return nil, err
	}
	before, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if before.Mode()&os.ModeSymlink != 0 || !before.Mode().IsRegular() {
		return nil, ErrInvalid
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) || opened.Mode()&os.ModeSymlink != 0 || !opened.Mode().IsRegular() {
		return nil, ErrInvalid
	}
	return io.ReadAll(f)
}

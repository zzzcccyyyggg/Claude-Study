package workspace

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// Mirrors commpkgs.status in an explicit copy only. A Windows file cannot
// supply an original Linux execute bit. Keep the version and missing list,
// but never claim the bridge is installed just because this file exists.
type offlineCommStatus struct {
	Ready           *bool    `json:"ready"`
	Missing         []string `json:"missing"`
	WechatVersion   *string  `json:"wechatVersion"`
	BridgeInstalled *bool    `json:"bridgeInstalled,omitempty"`
	Problem         string   `json:"problem,omitempty"`
}

const (
	commLib       = "usr/local/lib/workspace-mgr"
	commSpecDir   = commLib + "/comm"
	commSpecName  = "comm-packages.json"
	commCacheDir  = "var/cache/workspace-mgr/comm"
	commBridgeDir = commLib + "/wxbridge"
)

func offlineCommPackages(root *os.Root) *offlineCommStatus {
	// Older exports contain no sample. An explicitly empty file, however,
	// produces the original missing-manifest reply.
	raw, err := offlineOptional(root, commSpecDir, commSpecName, ManagedReadLimit)
	if err != nil || raw == nil {
		return nil
	}
	spec, parseErr := ParseCommSpec(raw)
	var present map[string]bool
	var bridge *bool
	if parseErr == nil {
		present, err = offlineCommCached(root, spec)
		if err != nil {
			return nil
		}
		bridge = offlineCommBridge(root)
	}
	status := commSpecStatus(spec, parseErr, present, bridge != nil && *bridge)
	out := &offlineCommStatus{
		Ready: &status.Ready, Missing: status.Missing, WechatVersion: status.WechatVersion,
		BridgeInstalled: bridge, Problem: status.Problem,
	}
	if parseErr == nil && bridge == nil && len(out.Missing) == 0 {
		out.Ready = nil
	}
	return out
}

func offlineCommBridge(root *os.Root) *bool {
	dir, err := offlineDir(root, commBridgeDir, false)
	if errors.Is(err, os.ErrNotExist) {
		return new(bool)
	}
	if err != nil {
		return nil
	}
	defer dir.Close()
	info, err := dir.Lstat("wxbridge")
	if errors.Is(err, os.ErrNotExist) {
		return new(bool)
	}
	if err != nil || bridgeHomeLink(info) {
		return nil
	}
	if !info.Mode().IsRegular() {
		return new(bool)
	}
	// Unix Lstat includes the link count. Do not follow or execute a file.
	if runtime.GOOS != "linux" || !offlineSingleLink(nil, info) {
		return nil
	}
	executable := info.Mode().Perm()&0111 != 0
	return &executable
}

// Only names accepted by ParseCommSpec may be probed. Read no package
// bytes. A missing directory means an empty cache, whereas an inaccessible
// parent, shared file or invalid local name cannot establish an inventory.
func offlineCommCached(root *os.Root, spec CommSpec) (map[string]bool, error) {
	dir, err := offlineDir(root, commCacheDir, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	items := spec.items()
	present := make(map[string]bool, len(items))
	for _, item := range items {
		if !filepath.IsLocal(item.File) || filepath.Base(item.File) != item.File {
			return nil, ErrInvalid
		}
		exists := offlineRegularSample(dir, item.File)
		if exists == nil {
			return nil, ErrManagedIO
		}
		if *exists {
			present[item.File] = true
		}
	}
	if runtime.GOOS == "windows" && len(present) > 0 {
		// NTFS may resolve both A.whl and a.whl to a single entry. Require
		// the literal Linux name, including case, before marking it present.
		return exactCommFiles(dir, present)
	}
	return present, nil
}

func exactCommFiles(dir *os.Root, candidates map[string]bool) (map[string]bool, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	found := make(map[string]bool, len(candidates))
	for i := 0; i < 256; i++ {
		names, readErr := f.Readdirnames(128)
		for _, name := range names {
			if candidates[name] {
				found[name] = true
			}
		}
		if readErr != nil && readErr != io.EOF {
			return nil, readErr
		}
		if len(found) == len(candidates) || readErr == io.EOF {
			return found, nil
		}
	}
	return nil, ErrManagedIO
}

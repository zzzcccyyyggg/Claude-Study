package wxbridge

import (
	"path"
	"regexp"
	"strings"
)

// All names describe a synthetic root. Never treat the paths in a record
// (home, target-home, etc.) as operating system paths.
const HostStateFile = "var/lib/workspace-ctl/state.json"
const HostHistoryFile = "study/session.bin"
const HostIndexFile = "study/host.json"
const HostLimitsFile = "etc/workspace-mgr/limits.conf"

var workspaceFolder = regexp.MustCompile(`^ws0[1-8]$`)
var commUnitFolder = regexp.MustCompile(`^ws0[1-8](?:\.slice|(?:-desktop|-setup)?\.service)\.d$`)
var homeFolder = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,15}$`)

var hostLayout = treeLayout{HostStateFile, 8 << 20, 1200, 1600, hostEntry, func(key string) int {
	switch {
	case path.Dir(key) == "study/bridges" && strings.HasSuffix(key, ".json") && workspaceFolder.MatchString(strings.TrimSuffix(path.Base(key), ".json")):
		return bridgeIndexLimit
	case strings.HasPrefix(key, "etc/systemd/system/"):
		return 4096
	case key == HostHistoryFile:
		return hostSessionBase
	case strings.Contains(key, "/data/transfer/in/"), strings.Contains(key, "/data/transfer/out/"), strings.Contains(key, "/"+nativeStagePrefix):
		return bridgeTreeLimit
	case key == HostLimitsFile:
		return 4096
	case strings.HasSuffix(key, "/target-home"), strings.HasSuffix(key, "/pc/station"):
		return 128
	default:
		return 512 << 10
	}
}}

// The directory whitelist also applies while walking an incomplete tree.
// No unrelated files (especially login material) are ever opened.
func hostEntry(dir, leaf string, folder bool) bool {
	if !validTreeLeaf(leaf) {
		return false
	}
	key := path.Join(dir, leaf)
	if folder {
		switch key {
		case "etc", "etc/systemd", "etc/systemd/system", "etc/workspace-mgr", "etc/workspace-mgr/wxbridge", "var", "var/lib", "var/lib/workspace-ctl", "var/lib/workspace-compute", "run", "run/workspace-compute", "home", "study", "study/bridges", "study/stations":
			return true
		}
		switch dir {
		case "etc/workspace-mgr/wxbridge", "var/lib/workspace-compute", "run/workspace-compute":
			return workspaceFolder.MatchString(leaf)
		case "etc/systemd/system":
			return commUnitFolder.MatchString(leaf)
		case "home":
			return homeFolder.MatchString(leaf)
		}
	} else {
		switch key {
		case HostStateFile, HostHistoryFile, HostIndexFile, HostLimitsFile:
			return true
		}
		switch dir {
		case "study/bridges", "study/stations":
			return strings.HasSuffix(leaf, ".json") && workspaceFolder.MatchString(strings.TrimSuffix(leaf, ".json"))
		}
		if path.Dir(dir) == "etc/systemd/system" {
			return commUnitFolder.MatchString(path.Base(dir)) && leaf == "50-workspace-comm.conf"
		}
		if workspaceFolder.MatchString(path.Base(dir)) {
			switch path.Dir(dir) {
			case "etc/workspace-mgr/wxbridge":
				return leaf == "off" || leaf == "contacts.json" || leaf == "mode.json" || leaf == "target-home"
			case "var/lib/workspace-compute":
				return leaf == "stations.json" || leaf == "policy.json" ||
					leaf == "seen.json" || leaf == "seen-2.json" || leaf == "seen-3.json"
			case "run/workspace-compute":
				return leaf == "stations.json"
			}
		}
	}
	parts := strings.SplitN(key, "/", 3)
	if len(parts) != 3 || parts[0] != "home" || !homeFolder.MatchString(parts[1]) {
		return false
	}
	rel := parts[2]
	switch rel {
	case ".local", ".local/state", ".local/state/pc":
		return folder
	case ".local/state/pc/station":
		return !folder
	case ".wxbridge", "data":
		return folder
	}
	return (strings.HasPrefix(rel, ".wxbridge/") || strings.HasPrefix(rel, "data/")) && treeEntry(path.Dir(rel), leaf, folder)
}

// ValidateHostTree also covers an in-memory tree during transcript replay.
func ValidateHostTree(tree BridgeTree) error { return hostLayout.validate(tree) }

// ValidateRecordedHostTree checks embedded seed bytes only. New directory
// imports and all disk writes always use the current classifier.
func ValidateRecordedHostTree(tree BridgeTree, legacy bool) error {
	return hostLayout.validateRecorded(tree, legacy)
}

func ReadHostTree(dir string) (BridgeTree, error)     { return hostLayout.read(dir) }
func (tree BridgeTree) WriteHostNew(dir string) error { return hostLayout.write(dir, tree) }

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"
	"unicode/utf8"
	"wscompute/station"
	"wscompute/workspace"
	"wscompute/wxbridge"
)

var errHostTree = errors.New("主机目录无法恢复，请核对分区、配属、站点和通信区文件")
var errHostReplay = errors.New("当前会话仍有不能单独迁移的记录，请先完成投递或改用 -offline-host-backup 保存本机历史")

// One snapshot at the head of the host history. Neither subsequent requests
// nor recovery can reopen the directory where the snapshot originated.
type hostSeed struct {
	// Old seeds did not queue notices for unsigned group markers. Preserve
	// their original replay even after the first post-upgrade operation.
	GroupNotices bool                `json:"group_notices,omitempty"`
	ImportID     string              `json:"import_id,omitempty"`
	Files        wxbridge.BridgeTree `json:"files"`
}

type hostManifest struct {
	EmptyPortGroup int               `json:"empty_port_group,omitempty"`
	Next           uint32            `json:"next_allocation,omitempty"`
	Allocations    map[string]uint32 `json:"allocations,omitempty"`
	Version        int               `json:"version"`
	At             time.Time         `json:"at"`
	Active         string            `json:"active,omitempty"`
	Names          map[string]string `json:"names,omitempty"`
	Replay         []string          `json:"replay_only,omitempty"`
	History        bool              `json:"with_history,omitempty"`
	Turns          bool              `json:"with_turns,omitempty"`
	Targets        bool              `json:"with_targets,omitempty"`
	Roles          bool              `json:"with_roles,omitempty"`
	Hashes         map[string]string `json:"sha256"`
}

func hostTime(at time.Time) bool { return !at.IsZero() && at.Unix() >= 0 && at.Year() < 9999 }

func checkHostFiles(tree wxbridge.BridgeTree) (hostManifest, error) {
	return checkRecordedHostFiles(tree, false)
}

func checkRecordedHostFiles(tree wxbridge.BridgeTree, legacy bool) (hostManifest, error) {
	m, err := inspectHostFiles(tree, legacy)
	if err == nil && !m.matches(tree) {
		return m, errHostTree
	}
	return m, err
}

func inspectHostFiles(tree wxbridge.BridgeTree, legacy bool) (hostManifest, error) {
	var m hostManifest
	if wxbridge.ValidateRecordedHostTree(tree, legacy) != nil {
		return m, errHostTree
	}
	for key, raw := range tree {
		if key == wxbridge.HostHistoryFile || strings.Contains(key, "/data/transfer/in/") || strings.Contains(key, "/data/transfer/out/") || strings.Contains(key, "/.wxbridge/xfer/out/") {
			continue
		}
		if !utf8.Valid(raw) {
			return m, errHostTree
		}
		if strings.HasSuffix(key, ".json") {
			if !json.Valid(raw) || !nativeUnique(json.NewDecoder(bytes.NewReader(raw)), 0, false) {
				return m, errHostTree
			}
			if restrictedJSON(raw) {
				return m, errHistorySensitive
			}
		} else if restrictedContent(raw) {
			return m, errHistorySensitive
		}
	}
	index, ok := tree[wxbridge.HostIndexFile]
	_, history := tree[wxbridge.HostHistoryFile]
	if !ok {
		if history {
			return m, errHostTree
		}
		return m, nil
	}
	if station.DecodeStrict(index, &m) != nil || m.Version != 1 || !hostTime(m.At) || m.History != history || !history && (len(m.Replay) != 0 || m.Turns || m.Targets) {
		return m, errHostTree
	}
	return m, nil
}

func (m hostManifest) matches(tree wxbridge.BridgeTree) bool {
	if m.Version == 0 {
		return true
	}
	if len(m.Hashes) != len(tree)-1 {
		return false
	}
	for k, data := range tree {
		if k != wxbridge.HostIndexFile && m.Hashes[k] != digestFile(data) {
			return false
		}
	}
	return true
}

func stationPaths(w workspace.Record) map[string]string {
	base := "var/lib/workspace-compute/" + w.ID + "/"
	return map[string]string{
		"compute/registry.json": base + "stations.json",
		"compute/stations.json": "run/workspace-compute/" + w.ID + "/stations.json",
		"compute/policy.json":   base + "policy.json",
		"compute/local.json":    "study/stations/" + w.ID + ".json",
		"pc/station":            "home/" + w.User + "/.local/state/pc/station",
	}
}

func hostControl(id string) string       { return "etc/workspace-mgr/wxbridge/" + id + "/" }
func hostRouteIndex(id string) string    { return "study/bridges/" + id + ".json" }
func hostHome(c workspace.Record) string { return "home/" + c.User + "/" }

// Destroyed rows retain their last port. Only a live allocation can
// establish the group. An interrupted migration requires journal replay.
func hostPortState(m *workspace.Manager) (empty, consistent bool) {
	base := 6768 + 1000*m.PortGroup()
	empty = true
	for _, u := range m.List() {
		if u.State == "destroyed" {
			continue
		}
		if u.Port < base || u.Port >= base+8 {
			return false, false
		}
		empty = false
	}
	return empty, true
}

func hostInventory(tree wxbridge.BridgeTree, index hostManifest, revision uint8) (*workspace.Manager, error) {
	if revision < 39 {
		if index.EmptyPortGroup != 0 {
			return nil, errHostTree
		}
		return workspace.LoadNativeStateV38(tree[wxbridge.HostStateFile])
	}
	m, e := workspace.LoadNativeState(tree[wxbridge.HostStateFile])
	if e != nil {
		return nil, errHostTree
	}
	empty, ok := hostPortState(m)
	if !ok && !index.History {
		return nil, errHostTree
	}
	if g := index.EmptyPortGroup; g != 0 {
		if !empty || g < 1 || g > 3 {
			return nil, errHostTree
		}
		if _, e := m.MigratePortGroup(nativeJSON(map[string]int{"portGroup": g})); e != nil {
			return nil, errHostTree
		}
	}
	return m, nil
}

func (z *zoneSession) hostFiles(backup bool) (wxbridge.BridgeTree, error) {
	return z.projectHost(backup, true)
}

func (z *zoneSession) projectHost(backup, includeFiles bool) (wxbridge.BridgeTree, error) {
	return z.projectHostFormat(backup, includeFiles, includeFiles)
}

// A backup can still contain the older projection without activity files.
// The session transcript remains authoritative for all backup formats.
func (z *zoneSession) projectHostFormat(backup, includeFiles, includeTurns bool) (wxbridge.BridgeTree, error) {
	return z.projectHostTargets(backup, includeFiles, includeTurns, true)
}

// Replay the older rule as a whole when validating a backup made before
// native target support. Those backups kept custom routes only in history.
func (z *zoneSession) projectHostTargets(backup, includeFiles, includeTurns, includeTargets bool) (wxbridge.BridgeTree, error) {
	if !backup && (z.manager.HasPendingComponents() || z.manager.HasFileServiceObservations() || z.hostContactsPending()) {
		return nil, errHostTree
	}
	state, e := z.manager.NativeState()
	if e != nil {
		return nil, errHostTree
	}
	tree := wxbridge.BridgeTree{wxbridge.HostStateFile: state, wxbridge.HostLimitsFile: z.installedLimits()}
	index := hostManifest{Version: 1, At: z.now, Active: z.comm, Names: maps.Clone(z.names), History: backup, Turns: backup && includeTurns, Hashes: map[string]string{}}
	empty, consistent := hostPortState(z.manager)
	if !consistent && !backup {
		return nil, errHostReplay
	}
	// Preserve the old journal projection byte for byte. An ordinary
	// snapshot has no journal to recover a non-default empty group.
	if empty && (!backup || z.history.SeedRevision >= 39 || len(z.history.Events) > 0 && z.history.Events[len(z.history.Events)-1].Revision >= 39) {
		index.EmptyPortGroup = z.manager.PortGroup()
	}
	if includeFiles {
		index.Next = z.serial
		index.Allocations = make(map[string]uint32)
	}
	if backup {
		point, e := z.history.checkpoint()
		if e != nil {
			return nil, e
		}
		tree[wxbridge.HostHistoryFile] = point["snapshot"].([]byte)
	}
	old := z.zoneRoute
	defer func() { z.zoneRoute = old }()
	for _, c := range z.manager.List() {
		if c.State == "destroyed" {
			continue
		}
		if c.Role == workspace.Work {
			files, e := z.manager.NativeStations(c.ID)
			if e != nil {
				return nil, errHostTree
			}
			if !backup && z.exportStationSeen(c.ID, tree) != nil {
				return nil, errHostTree
			}
			keys := stationPaths(c)
			for k, data := range files {
				if keys[k] == "" {
					return nil, errHostTree
				}
				tree[keys[k]] = data
			}
			continue
		}
		files, e := z.manager.NativeControl(c.ID)
		if e != nil {
			return nil, errHostTree
		}
		if pending, ok := z.hostContacts[c.ID]; backup && ok {
			files["contacts.json"], e = workspace.PendingControlRoster(c, []byte(pending))
			if e != nil {
				return nil, errHostTree
			}
		}
		for key, data := range files {
			tree[hostControl(c.ID)+key] = data
		}
		r := z.routes[c.ID]
		request := z.requestedMode(c.ID)
		if request.mode != "" {
			data, e := workspace.NativeMode(request.mode, request.seq)
			if e != nil {
				return nil, errHostTree
			}
			tree[hostControl(c.ID)+"mode.json"] = data
		}
		if r == nil {
			continue
		}
		z.zoneRoute = r
		if includeFiles {
			index.Allocations[c.ID] = r.allocation
		}
		route, e := z.routeSnapshotWithTurns(true, includeFiles, backup, includeTurns, includeTargets)
		if e != nil {
			if !backup || !errors.Is(e, errNative) && !errors.Is(e, errHistoryCapacity) {
				return nil, errors.Join(errHostReplay, e)
			}
			// Some pending deliveries (e.g. interrupted downloads) can only be
			// restored from the original transcript; never approximate their status.
			index.Replay = append(index.Replay, c.ID)
			continue
		}
		if backup && includeTargets && r.loop.connection != nil && (r.loop.connection.customTargets || r.loop.connection.applied.configured()) {
			index.Targets = true
		}
		target, ok := z.manager.Get(c.Target)
		if !ok {
			return nil, errHostTree
		}
		meta, e := readNativeIndex(route)
		if e != nil {
			return nil, e
		}
		// Pending native retries pin an engine and worktree even when the
		// connection uses only built-in targets. Replay the same projection.
		if backup && includeTargets && !index.Targets {
			for _, link := range meta.Tasks {
				if link.Retry != "" {
					index.Targets = true
					break
				}
			}
		}
		delete(route, "snapshot.json")
		route[nativeControl] = files["contacts.json"]
		meta.seal(route)
		for name, v := range route {
			var key string
			switch {
			case name == nativeControl:
				continue
			case name == "snapshot.json":
				key = hostRouteIndex(c.ID)
			case strings.HasPrefix(name, nativeRoot):
				key = hostHome(c) + name
			case strings.HasPrefix(name, nativeInput), strings.HasPrefix(name, nativeOutputRoot):
				key = hostHome(target) + name
			default:
				return nil, errHostTree
			}
			// Two different communication zones must never point at one shared
			// path, even when the current bytes happen to match.
			if _, already := tree[key]; already {
				return nil, errHostReplay
			}
			tree[key] = v
		}
	}
	for key, v := range tree {
		index.Hashes[key] = digestFile(v)
	}
	tree[wxbridge.HostIndexFile] = nativeJSON(index)
	if _, e := checkHostFiles(tree); e != nil {
		return nil, e
	}
	return tree, nil
}

// Remove only files for the current allocation from a shallow copy. All
// leftover files are rejected, including keys from an unrelated account.
func takeHostPrefix(rest wxbridge.BridgeTree, prefix string) map[string][]byte {
	out := map[string][]byte{}
	for k, v := range rest {
		if strings.HasPrefix(k, prefix) {
			out[strings.TrimPrefix(k, prefix)] = v
			delete(rest, k)
		}
	}
	return out
}

func takeRouteFiles(c, target workspace.Record, roster []byte, rest wxbridge.BridgeTree) (wxbridge.BridgeTree, error) {
	out := wxbridge.BridgeTree{nativeControl: roster}
	names := map[string]bool{}
	for k, b := range takeHostPrefix(rest, hostHome(c)+nativeRoot) {
		out[nativeRoot+k] = b
		if k == "batch.json" || strings.HasSuffix(k, "/batch.json") {
			files, ok := wxbridge.BatchNames(b)
			if !ok {
				return nil, errHostTree
			}
			for _, name := range files {
				names[name] = true
			}
		}
	}
	if raw, ok := rest[hostRouteIndex(c.ID)]; ok {
		var idx nativeIndex
		if station.DecodeStrict(raw, &idx) != nil {
			return nil, errHostTree
		}
		for _, binding := range idx.Tasks {
			for _, name := range binding.Names {
				names[name] = true
			}
		}
		out["snapshot.json"] = raw
		delete(rest, hostRouteIndex(c.ID))
	}
	if e := takeOutputFiles(target, out, rest); e != nil {
		return nil, e
	}
	for name := range names {
		if !station.ValidSharedName(name) {
			return nil, errHostTree
		}
		key := hostHome(target) + nativeInput + name
		v, ok := rest[key]
		if !ok {
			return nil, errHostTree
		}
		out[nativeInput+name] = v
		delete(rest, key)
	}
	return out, nil
}

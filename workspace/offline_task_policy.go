package workspace

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"strconv"
	"strings"
)

// ParseOfflineTaskProfile bounds both a policy edit and the first import of
// a standalone policy. A malformed station limit must not silently become 1.
func ParseOfflineTaskProfile(data []byte) (HostProfile, error) {
	f, err := ParseHostProfile(data)
	if err != nil || !f.ComputeValid || !f.Compute || !f.CommValid {
		return HostProfile{}, ErrDenied
	}
	lines := scanFeatureLines(string(data))
	if lines.compute.count != 1 || strings.TrimSpace(lines.compute.value) != "task" ||
		lines.stations.count > 1 || lines.stations.count == 1 && strings.TrimSpace(lines.stations.value) != strconv.Itoa(f.MaxStations) {
		return HostProfile{}, ErrDenied
	}
	return f, nil
}

// These are the same documents the station importer uses. The private
// registry is not evidence of pairing. Never inspect keys or offer files.
func (c *offlineControl) policyInputs(rec Record) (map[string][]byte, error) {
	base := "var/lib/workspace-compute/" + rec.ID
	files := map[string][]byte{}
	for _, file := range []struct{ key, dir, name string }{
		{stationsPolicy, base, "policy.json"},
		{stationsRegistry, base, "stations.json"},
		{stationsPublished, "run/workspace-compute/" + rec.ID, "stations.json"},
		{stationsLocal, "study/stations", rec.ID + ".json"},
		{stationsChoice, "home/" + rec.User + "/.local/state/pc", "station"},
	} {
		data, err := offlineOptional(c.root, file.dir, file.name, 32<<10)
		if err != nil {
			return nil, err
		}
		if data != nil {
			files[file.key] = data
		}
	}
	return files, nil
}

func (c *offlineControl) setTaskPolicy(rec Record, raw []byte) (ComputeSettings, error) {
	const step = "本地算力站"
	var empty ComputeSettings
	failed := &SetupError{6, step, "这一步失败"}
	profile, err := ParseOfflineTaskProfile([]byte(c.limits))
	if err != nil {
		return empty, &SetupError{3, step, "离线目录只支持明确的固定任务上限"}
	}
	// Never use the manager's demo defaults to authorize a copied installation.
	c.manager.profile = profile
	before, err := c.policyInputs(rec)
	if err != nil {
		return empty, failed
	}
	check := before
	if len(before) == 1 && before[stationsPolicy] != nil {
		// compute.set_tiers can precede the first registration. Validate a
		// previous standalone policy without creating any station files.
		check = maps.Clone(before)
		check[stationsRegistry] = (StationState{mode: "single"}).Registry()
	}
	conflict := &SetupError{3, step, "离线算力站设置不一致或上限尚未同步"}
	if c.manager.LoadNativeStations(rec.ID, check) != nil || c.manager.HostRefreshPending() {
		return empty, conflict
	}
	settings, err := c.manager.SetComputeTiers(rec.ID, raw)
	if errors.Is(err, ErrInvalid) {
		return empty, &SetupError{2, "参数校验", "请求不合法"}
	}
	if err != nil {
		return empty, &SetupError{3, step, "超过这台服务器安装时选的上限"}
	}
	// Recheck the input files and the two backup markers while holding the
	// offline writer lock. Replace only policy.json, including on a retry.
	state, err := offlineRead(c.stateDir, "state.json", 512<<10)
	if err != nil || !bytes.Equal(c.state.data, state.data) {
		return empty, failed
	}
	limits, err := offlineOptional(c.root, "etc/workspace-mgr", "limits.conf", ManagedReadLimit)
	if err != nil || string(limits) != c.limits || !offlineMutable(c.root) {
		return empty, failed
	}
	current, err := c.policyInputs(rec)
	if err != nil || !maps.EqualFunc(before, current, bytes.Equal) {
		return empty, failed
	}
	dir, err := offlineDir(c.root, "var/lib/workspace-compute/"+rec.ID, true)
	if err != nil {
		return empty, failed
	}
	defer dir.Close()
	// Orphaned telemetry cannot establish a registration. As in the station
	// importer, reject a stale slot instead of detaching it from its owner.
	for i, name := range []string{"seen.json", "seen-2.json", "seen-3.json"} {
		if _, paired := c.manager.records[rec.ID].stations.rows[i+1]; !paired {
			if _, err := dir.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				return empty, conflict
			}
		}
	}
	saved, err := offlineRead(dir, "policy.json", 32<<10)
	old := before[stationsPolicy]
	content := stationLine(map[string]any{"server": settings.Server, "set": settings.Tiers})
	if err != nil || (saved.data == nil) != (old == nil) || !bytes.Equal(saved.data, old) ||
		offlineReplace(dir, "policy.json", saved, content) != nil {
		return empty, failed
	}
	return settings, nil
}

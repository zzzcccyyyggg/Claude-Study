package workspace

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"strconv"
	"strings"
)

// ParseOfflineTaskProfile accepts only a profile that permits task edits.
// The read-only importer can also handle an explicitly disabled host.
func ParseOfflineTaskProfile(data []byte) (HostProfile, error) {
	f, err := parseOfflineComputeProfile(data)
	if err != nil || !f.Compute || !f.CommValid {
		return HostProfile{}, ErrDenied
	}
	return f, nil
}

// ValidateOfflinePolicySeed permits a first import after an explicit
// shutdown, even if no PC has been paired yet. LoadNativeStations still
// requires the saved server and set arrays to be empty in that case.
func ValidateOfflinePolicySeed(data []byte) error {
	f, err := parseOfflineComputeProfile(data)
	if err != nil || !f.CommValid || scanFeatureLines(string(data)).compute.count != 1 {
		return ErrDenied
	}
	return nil
}

// A compatibility pass can also remove a grant when compute is disabled.
// A missing COMPUTE line is off in the original installation reader.
func parseOfflineComputeProfile(data []byte) (HostProfile, error) {
	f, err := parseInstalledProfile(data)
	if err != nil || !f.ComputeValid {
		return HostProfile{}, ErrDenied
	}
	lines := scanFeatureLines(string(data))
	if lines.compute.count > 1 || lines.compute.count == 1 && !oneOfCommandWords(strings.TrimSpace(lines.compute.value), "task", "off") ||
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

func (c *offlineControl) samePolicyInputs(rec Record, before map[string][]byte) bool {
	state, err := offlineRead(c.stateDir, "state.json", 512<<10)
	if err != nil || !bytes.Equal(c.state.data, state.data) {
		return false
	}
	limits, err := offlineOptional(c.root, "etc/workspace-mgr", "limits.conf", ManagedReadLimit)
	if err != nil || string(limits) != c.limits || !offlineMutable(c.root) {
		return false
	}
	current, err := c.policyInputs(rec)
	return err == nil && maps.EqualFunc(before, current, bytes.Equal)
}

// Orphaned telemetry cannot establish a registration. As in the station
// importer, reject a stale slot instead of detaching it from its owner.
func (s *stationSet) seenFilesConsistent(dir *os.Root) bool {
	for i, name := range []string{"seen.json", "seen-2.json", "seen-3.json"} {
		if _, paired := s.rows[i+1]; !paired {
			if _, err := dir.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				return false
			}
		}
	}
	return true
}

// Load only validated documents into the command-local manager. A pending
// installation write needs the original replay state, not an inferred grant.
func (c *offlineControl) loadPolicyInputs(id string, profile HostProfile, files map[string][]byte) (*stationSet, error) {
	c.manager.profile = profile
	if len(files) == 1 && files[stationsPolicy] != nil {
		// compute.set_tiers can precede the first registration. Validate a
		// previous standalone policy without creating any station files.
		files = maps.Clone(files)
		files[stationsRegistry] = (StationState{mode: "single"}).Registry()
	}
	if c.manager.LoadNativeStations(id, files) != nil {
		return nil, ErrInvalid
	}
	s := &c.manager.records[id].stations
	if s.retry != nil {
		return nil, ErrDenied
	}
	return s, nil
}

func (c *offlineControl) setTaskPolicy(rec Record, raw []byte) (ComputeSettings, error) {
	const step = "本地算力站"
	var empty ComputeSettings
	failed := &SetupError{6, step, "这一步失败"}
	profile, err := ParseOfflineTaskProfile([]byte(c.limits))
	if err != nil || !profile.resources.matchesGroup(c.manager.PortGroup()) {
		return empty, &SetupError{3, step, "离线目录只支持明确的固定任务上限"}
	}
	before, err := c.policyInputs(rec)
	if err != nil {
		return empty, failed
	}
	conflict := &SetupError{3, step, "离线算力站设置不一致或上限尚未同步"}
	s, err := c.loadPolicyInputs(rec.ID, profile, before)
	if err != nil {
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
	if !c.samePolicyInputs(rec, before) {
		return empty, failed
	}
	dir, err := offlineDir(c.root, "var/lib/workspace-compute/"+rec.ID, true)
	if err != nil {
		return empty, failed
	}
	defer dir.Close()
	if !s.seenFilesConsistent(dir) {
		return empty, conflict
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

package workspace

import (
	"bytes"
	"errors"
	"os"
)

// In an offline copy the already published slots are the only evidence of
// registration. Never read keys, infer pairing from a label, or add a slot
// to the runtime list just because the administrator gave it a name.
func (c *offlineControl) stations(rec Record, raw []byte, maximum int) (StationSettings, error) {
	const step = "本地算力站"
	invalid := &SetupError{2, "参数校验", "请求不合法"}
	failed := &SetupError{6, step, "这一步失败"}
	_, labels, err := stationPatch(raw, false)
	if err != nil {
		var usage *UsageError
		if errors.As(err, &usage) {
			return StationSettings{}, usage
		}
		return StationSettings{}, invalid
	}
	for _, label := range labels {
		if !nativeStationLabel(label) {
			return StationSettings{}, invalid
		}
	}
	registryPath := "var/lib/workspace-compute/" + rec.ID
	old, err := offlineOptional(c.root, registryPath, "stations.json", 32<<10)
	if err != nil {
		return StationSettings{}, failed
	}
	s := stationSet{rows: map[int]Station{}, labels: map[int]string{}}
	if old != nil && !s.loadStationMeta(old) {
		return StationSettings{}, failed
	}
	run, err := offlineDir(c.root, "run/workspace-compute/"+rec.ID, false)
	var published offlineFile
	if err == nil {
		defer run.Close()
		published, err = offlineRead(run, "stations.json", 32<<10)
		if err != nil || published.data != nil && !loadOfflinePublished(&s, published.data, old != nil) {
			return StationSettings{}, failed
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return StationSettings{}, failed
	}
	c.manager.profile.MaxStations = maximum
	c.manager.records[rec.ID].stations = s
	settings, err := c.manager.ConfigureStations(rec.ID, raw)
	if err != nil {
		return StationSettings{}, invalid
	}
	snapshot, err := c.manager.StationState(rec.ID, c.now)
	if err != nil {
		return StationSettings{}, failed
	}
	dir, err := offlineDir(c.root, registryPath, true)
	if err != nil {
		return StationSettings{}, failed
	}
	defer dir.Close()
	before, err := offlineRead(dir, "stations.json", 32<<10)
	if err != nil || (before.data == nil) != (old == nil) || !bytes.Equal(before.data, old) ||
		offlineReplace(dir, "stations.json", before, snapshot.Registry()) != nil {
		return StationSettings{}, failed
	}
	if run != nil && offlineReplace(run, "stations.json", published, snapshot.Published()) != nil {
		return StationSettings{}, &SetupError{6, step, "已保存算力站设置，但没能更新工作区清单"}
	}
	return settings, nil
}

// A previous write may have committed the registry before failing to publish.
// The private mode and labels win on retry. A conflicting expiration is never
// a cosmetic update and cannot be resolved by this command.
func loadOfflinePublished(s *stationSet, data []byte, hasRegistry bool) bool {
	published := stationSet{rows: map[int]Station{}, labels: map[int]string{}}
	if !published.loadStationRows(data, false, &importedStationLimits{}) {
		return false
	}
	if !hasRegistry {
		*s = published
		return true
	}
	for slot, row := range published.rows {
		if !published.expiry[slot].Equal(s.expiry[slot]) {
			return false
		}
		row.Label = s.labels[slot]
		s.rows[slot] = row
	}
	return true
}

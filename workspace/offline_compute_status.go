package workspace

import (
	"encoding/json"
	"strconv"
	"unicode/utf8"
)

// read_policy reports the saved set independently of the current host
// features. Reading a tier here never grants it to a station.
func offlineTierSet(raw []byte) []string {
	var items []json.RawMessage
	if !stateObject(raw).read("set", &items) {
		return []string{}
	}
	var tiers []string
	for _, item := range items {
		tiers = append(tiers, telemetryString(item))
	}
	return orderedTiers(tiers)
}

// Like compute.read_meta, keep valid fields independently for display.
// The mutating stations command still requires a fully valid registry.
func offlineStationMeta(raw []byte) stationSet {
	s := stationSet{mode: "single", rows: map[int]Station{}, labels: map[int]string{}}
	meta := stateObject(raw)
	if telemetryString(meta["mode"]) == "multi" {
		s.mode = "multi"
	}
	slots := stateObject(meta["slots"])
	for n := 1; n <= ComputeMaxStations; n++ {
		row := stateObject(slots[strconv.Itoa(n)])
		label := telemetryString(row["label"])
		if utf8.RuneCountInString(label) <= 16 {
			label = featureTrim(label)
			if nativeStationLabel(label) {
				s.labels[n] = label
			}
		}
		if exp, ok := telemetryTime(telemetryString(row["expires"])); ok {
			s.expiry[n] = exp
		}
	}
	return s
}

// computeStatus is compute.py's status projection with the gateway unavailable.
// Published slots stand in for registrations, as in offlineControl.stations.
// Do not consult SSH keys, pair files, real gateways or the old online bit.
func (c *offlineControl) computeStatus(rec Record, features HostFeatures) (map[string]any, error) {
	const limit = 32 << 10
	failed := &SetupError{6, "本地算力站", "无法读取离线算力站状态"}
	base := "var/lib/workspace-compute/" + rec.ID
	meta, err := offlineOptional(c.root, base, "stations.json", limit)
	if err != nil {
		return nil, failed
	}
	s := offlineStationMeta(meta)
	published, err := offlineOptional(c.root, "run/workspace-compute/"+rec.ID, "stations.json", limit)
	if err != nil || published != nil && !loadOfflinePublished(&s, published, meta != nil) {
		return nil, failed
	}
	// Only an existing, validated study snapshot can represent a pending
	// synthetic offer. A label or a file named pair.json is never evidence.
	local, err := offlineOptional(c.root, "study/stations", rec.ID+".json", limit)
	if err != nil || local != nil && (published == nil || !s.loadStationLive(local, 34, &importedStationLimits{})) {
		return nil, failed
	}
	policy, err := offlineOptional(c.root, base, "policy.json", limit)
	if err != nil {
		return nil, failed
	}
	out := map[string]any{
		"id": rec.ID, "enabled": features.Compute.Enabled, "valid": features.Compute.Valid,
		"server": features.Compute.Tiers, "set": offlineTierSet(policy),
		"mode": s.mode, "maxStations": features.MaxStations,
	}
	seenNames := [...]string{"", "seen.json", "seen-2.json", "seen-3.json"}
	var rows []map[string]any
	for n := 1; n <= ComputeMaxStations; n++ {
		_, paired := s.rows[n]
		p := s.pending[n]
		p.expired = !p.expires.After(c.now)
		waiting := p.id != "" && !p.expired
		if n > features.MaxStations && !paired && !waiting {
			continue
		}
		row := map[string]any{"slot": n, "label": s.labels[n], "paired": paired, "waiting": waiting, "online": false}
		if p.id != "" {
			row["pending"] = p.status()
		}
		if paired {
			exp := s.expiry[n]
			row["expires"], row["expired"] = nil, !exp.IsZero() && !exp.After(c.now)
			if !exp.IsZero() {
				row["expires"] = exp.Format("2006-01-02T15:04:05Z")
			}
			raw, err := offlineOptional(c.root, base, seenNames[n], limit)
			if err != nil {
				return nil, failed
			}
			seen := ReadTelemetrySeen(raw)
			if seen.LastOnline != "" {
				row["lastOnline"] = seen.LastOnline
			}
			if seen.LastXfer != nil {
				row["last_xfer"] = seen.LastXfer
			}
		}
		if n == 1 {
			for _, key := range []string{"paired", "waiting", "online", "pending", "lastOnline", "last_xfer"} {
				if value, ok := row[key]; ok {
					out[key] = value
				}
			}
		}
		rows = append(rows, row)
	}
	out["stations"] = rows
	return out, nil
}

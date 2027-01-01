package workspace

import (
	"bytes"
	"errors"
	"os"
)

// File-only subset of compat.run. Report IDs for repair and retry without
// exposing paths, station details or the names on any contact list.
type offlineRefreshResult struct {
	Scope         string   `json:"scope"`
	CommControl   int      `json:"commControl,omitempty"`
	ComputeLimits int      `json:"computeLimits,omitempty"`
	Failed        []string `json:"failed,omitempty"`
}

func (c *offlineControl) refreshOfflineFiles(features Features) offlineRefreshResult {
	result := offlineRefreshResult{Scope: "offline-contact-files-only"}
	profile, profileErr := parseOfflineComputeProfile([]byte(c.limits))
	if !profile.resources.matchesGroup(c.manager.PortGroup()) {
		profileErr = ErrInvalid
	}
	for _, rec := range c.manager.List() {
		if rec.Role == Work {
			if rec.State == "destroying" || rec.State == "destroyed" {
				continue
			}
			found, changed, err := c.refreshTaskLimits(rec, profile, profileErr)
			if found || err != nil {
				result.Scope = "offline-contact-and-compute-files-only"
			}
			if err != nil {
				result.Failed = append(result.Failed, rec.ID)
			} else if changed {
				result.ComputeLimits++
			}
			continue
		}
		// The original also refreshes a destroying workspace if its
		// control directory still exists. Do not recreate that directory.
		if rec.Role != Comm || rec.State == "destroyed" || (len(rec.Contacts) == 0 && rec.Contact == "") {
			continue
		}
		changed, err := c.refreshRoster(rec, features)
		if err != nil {
			result.Failed = append(result.Failed, rec.ID)
		} else if changed {
			result.CommControl++
		}
	}
	return result
}

func (c *offlineControl) refreshRoster(rec Record, features Features) (bool, error) {
	dir, err := offlineDir(c.root, commRoleControl+rec.ID, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer dir.Close()
	want, err := nativeRosterText(rec, features)
	if err != nil {
		return false, err
	}
	before, err := offlineRead(dir, "contacts.json", 16<<10)
	if err != nil || bytes.Equal(before.data, want) {
		return false, err
	}
	if err := offlineReplace(dir, "contacts.json", before, want); err != nil {
		return false, err
	}
	return true, nil
}

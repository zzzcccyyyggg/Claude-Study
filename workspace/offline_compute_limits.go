package workspace

import (
	"bytes"
	"errors"
	"os"
)

// File-only part of compute.refresh_server_limits. A missing policy means
// there is no installation to refresh. Never create a registry or run tree.
func (c *offlineControl) refreshTaskLimits(rec Record, target HostProfile, profileErr error) (bool, bool, error) {
	dir, err := offlineDir(c.root, "var/lib/workspace-compute/"+rec.ID, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	defer dir.Close()
	policy, err := offlineRead(dir, "policy.json", 32<<10)
	if err != nil || policy.data == nil {
		return false, false, err
	}
	if profileErr != nil {
		return true, false, profileErr
	}
	files, err := c.policyInputs(rec)
	if err != nil || !bytes.Equal(policy.data, files[stationsPolicy]) {
		return true, false, ErrInvalid
	}
	// The saved server and advertised max may legitimately predate the new
	// profile. Validate the entire snapshot against its own previous limits.
	previous := target
	var server []string
	if !stateObject(policy.data).read("server", &server) {
		return true, false, ErrInvalid
	}
	previous.Compute = len(server) != 0
	raw := files[stationsPublished]
	if raw != nil && !stateObject(raw).read("max", &previous.MaxStations) {
		return true, false, ErrInvalid
	}
	s, err := c.loadPolicyInputs(rec.ID, previous, files)
	if err != nil || !s.hasPolicy() || !s.seenFilesConsistent(dir) {
		return true, false, ErrInvalid
	}
	// Intersection only. Switching the installation back on cannot restore
	// a set that an earlier pass cleared.
	nextPolicy := policy.data
	if previous.Compute != target.Compute {
		nextPolicy = stationLine(map[string]any{"server": taskList(target.Compute), "set": taskList(target.Compute && len(s.grant) != 0)})
	}
	var run *os.Root
	var published offlineFile
	var nextPublished []byte
	if raw != nil {
		run, err = offlineDir(c.root, "run/workspace-compute/"+rec.ID, false)
		if err != nil {
			return true, false, err
		}
		defer run.Close()
		published, err = offlineRead(run, "stations.json", 32<<10)
		if err != nil || !bytes.Equal(published.data, raw) {
			return true, false, ErrInvalid
		}
		// The published slots are the only evidence of existing registrations.
		// Keep them even above the new max. Never revive an expired slot.
		for slot, row := range s.rows {
			if until := s.expiry[slot]; !until.IsZero() && !until.After(c.now) {
				row.Expired = true
				s.rows[slot] = row
			}
		}
		state, err := s.snapshot(target.MaxStations, nil)
		if err != nil {
			return true, false, err
		}
		nextPublished = state.Published()
	}
	if !c.samePolicyInputs(rec, files) {
		return true, false, ErrHomeConflict
	}
	changed, err := commitTaskLimits(dir, run, policy, published, nextPolicy, nextPublished)
	return true, changed, err
}

// Write the public inventory first. If the policy cannot be replaced, roll
// back only our own publication. A rollback cannot restore an older grant.
func commitTaskLimits(dir, run *os.Root, policy, published offlineFile, nextPolicy, nextPublished []byte) (bool, error) {
	relisted := run != nil && !bytes.Equal(published.data, nextPublished)
	if relisted {
		if err := offlineReplace(run, "stations.json", published, nextPublished); err != nil {
			return false, err
		}
	}
	if err := offlineReplace(dir, "policy.json", policy, nextPolicy); err != nil {
		if relisted {
			written := offlineFile{data: nextPublished, mode: published.mode}
			if rollback := offlineReplace(run, "stations.json", written, published.data); rollback != nil {
				return false, rollback
			}
		}
		return false, err
	}
	return relisted || !bytes.Equal(policy.data, nextPolicy), nil
}

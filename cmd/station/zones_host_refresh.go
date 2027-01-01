package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"wscompute/workspace"
)

// Preserve the distinction between deliberately disabled and malformed
// values. An empty value is an invalid option in the original reader, too.
// This keeps invalid flags across replay without storing the original text.
func observedLimits(f workspace.HostProfile) []byte {
	data := f.LimitsText()
	if !f.CommValid {
		data = bytes.Replace(data, []byte("COMM=off\n"), []byte("COMM=\n"), 1)
	}
	if !f.ComputeValid {
		data = bytes.Replace(data, []byte("COMPUTE=off\n"), []byte("COMPUTE=\n"), 1)
	}
	return data
}

func (z *zoneSession) installedLimits() []byte {
	if !z.observedProfile {
		return z.manager.NativeLimits()
	}
	return observedLimits(z.manager.HostProfile())
}

// The original timer reads the current installation file. The local
// simulator receives those bytes from the operator, never from a chat
// message or from a path supplied by a caller.
func (q *compatPoll) checkRefreshFields(raw []byte) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return workspace.ErrInvalid
	}
	for key, value := range fields {
		for _, name := range []string{"hostLimits", "commWriteFailed", "computeWriteFailed"} {
			if strings.EqualFold(key, name) && (key != name || bytes.Equal(value, []byte("null"))) {
				return workspace.ErrInvalid
			}
		}
	}
	if q.HostLimits == nil {
		if q.CommWriteFailed != nil || q.ComputeWriteFailed != nil {
			return workspace.ErrInvalid
		}
		return nil
	}
	// A supplied count, even zero, cannot stand in for a measured change.
	for key, value := range fields {
		if !strings.EqualFold(key, "refresh") {
			continue
		}
		var counts map[string]json.RawMessage
		if json.Unmarshal(value, &counts) != nil {
			return workspace.ErrInvalid
		}
		for field := range counts {
			if strings.EqualFold(field, "commControl") || strings.EqualFold(field, "computeLimits") {
				return workspace.ErrInvalid
			}
		}
	}
	for _, ids := range [][]string{q.CommWriteFailed, q.ComputeWriteFailed} {
		if len(ids) > 8 {
			return workspace.ErrInvalid
		}
		slices.Sort(ids)
		for i, id := range ids {
			if len(id) != 4 || id[:3] != "ws0" || id[3] < '1' || id[3] > '8' || i > 0 && ids[i-1] == id {
				return workspace.ErrInvalid
			}
		}
	}
	return nil
}

func (z *zoneSession) checkedHostProfile(q compatPoll) (workspace.HostProfile, error) {
	var zero workspace.HostProfile
	if q.HostLimits == nil || z.legacyV33 {
		return zero, workspace.ErrInvalid
	}
	if z.vmEnabled {
		return zero, workspace.ErrDenied
	}
	parse := z.manager.ParseRefreshProfile
	if z.legacyV38 {
		parse = workspace.ParseHostProfile
	}
	profile, err := parse([]byte(*q.HostLimits))
	if err != nil {
		return zero, err
	}
	for _, ids := range []struct {
		role   string
		failed []string
	}{{workspace.Comm, q.CommWriteFailed}, {workspace.Work, q.ComputeWriteFailed}} {
		for _, id := range ids.failed {
			rec, ok := z.manager.Get(id)
			if !ok || rec.Role != ids.role || rec.State == "destroyed" || rec.State == "destroying" {
				return zero, workspace.ErrInvalid
			}
		}
	}
	return profile, nil
}

// Resolve retries and canonicalize observations before charging the journal.
// A second unchanged installation does not consume a slot. An explicit set
// of historical counters is an inspection, never an implicit retry.
func (z *zoneSession) prepareHostRefresh(q *compatPoll) (*workspace.HostProfile, error) {
	pending := z.hostContactsPending() || z.manager.HostRefreshPending()
	if q.HostLimits == nil {
		if !pending || q.Refresh.CommControl != 0 || q.Refresh.ComputeLimits != 0 {
			return nil, nil
		}
		text := string(z.installedLimits())
		q.HostLimits = &text
	}
	next, err := z.checkedHostProfile(*q)
	if err != nil {
		return nil, err
	}
	if !pending && next == z.manager.HostProfile() && bytes.Equal(z.installedLimits(), observedLimits(next)) {
		q.HostLimits = nil
		q.ComputeWriteFailed = nil
		q.CommWriteFailed = nil
		return nil, nil
	}
	// Comments and unrecognized file contents never belong in a snapshot.
	text := string(observedLimits(next))
	q.HostLimits = &text
	return &next, nil
}

func (z *zoneSession) refreshInstallation(q compatPoll, report *workspace.FWCompatReport) error {
	next, err := z.checkedHostProfile(q)
	if err != nil {
		return err
	}
	if z.replaying && *q.HostLimits != string(observedLimits(next)) {
		return workspace.ErrInvalid
	}
	before := z.hostContacts
	z.captureHostContacts()
	changed, err := z.manager.RefreshHostProfile(next, q.ComputeWriteFailed)
	if err != nil {
		z.hostContacts = before
		return err
	}
	z.observedProfile = true
	report.ComputeLimits = changed
	report.CommControl = z.refreshHostContacts(q.CommWriteFailed)
	return nil
}

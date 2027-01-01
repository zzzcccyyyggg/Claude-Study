package main

import (
	"maps"
	"regexp"

	"wscompute/workspace"
)

type panelRegion struct {
	workspace.LocaleSummary
	MachineIDSet bool `json:"machineIdSet"`
}

var panelStepPattern = regexp.MustCompile(`^[\x{4e00}-\x{9fff}A-Za-z0-9 _-]{1,20}$`)

// The persisted status is independent of the one derived for display.
// Missing or unrecognized observations have no positive interpretation.
func panelDetailState(derived string, step *string) (string, any) {
	switch derived {
	case "running", "stopped", "destroyed":
		return derived, nil
	case "failed":
		if step != nil && panelStepPattern.MatchString(*step) {
			return "failed", *step
		}
	}
	return "failed", "对账"
}

// Keep record separate from the card. No status caches, job descriptions,
// host paths, machine identifiers or extra observation fields belong here.
func panelStaticRecord(card row, region panelRegion) row {
	record := row{"identity": region}
	for _, key := range []string{
		"id", "user", "role", "state", "failedStep", "homeKept", "port", "cpus", "memoryMB",
		"setupVersion", "setupMissing", "components", "target", "contact", "contacts",
		"groups", "link", "xfer", "openPorts", "openPortNames",
	} {
		record[key] = card[key]
	}
	return record
}

// Called with p.mu held after the event has committed. Only HTTP GETs use
// this representation. Do not change the JSONL reply or any replay inputs.
func (p *localPanel) projectWorkspaceRead(path string, data any) any {
	const collection = "/api/workspaces"
	if rows, ok := data.([]row); ok && path == collection {
		out := make([]row, len(rows))
		for i, item := range rows {
			out[i] = maps.Clone(item)
			id, _ := item["id"].(string)
			if locale, set, err := p.z.manager.PanelIdentity(id); err == nil {
				out[i]["identity"] = panelRegion{locale, set}
			}
		}
		return out
	}
	card, ok := data.(row)
	id, _ := card["id"].(string)
	if !ok || id == "" || path != collection+"/"+id {
		return data
	}
	locale, set, err := p.z.manager.PanelIdentity(id)
	if err != nil {
		return data
	}
	out := maps.Clone(card)
	out["record"] = panelStaticRecord(card, panelRegion{locale, set})
	derived, _ := card["derivedState"].(string)
	step, _ := card["failedStep"].(*string)
	out["state"], out["failedStep"] = panelDetailState(derived, step)
	// Only the HTTP caches may add observations for this displayed state.
	delete(out, "memoryNow")
	delete(out, "wxbridge")
	return out
}

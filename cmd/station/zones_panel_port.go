package main

import (
	"strings"
	"wscompute/workspace"
)

// Match exactly the same workspace ID grammar as the panel planner.
func panelPortTarget(method, path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/api/workspaces/")
	if !ok || method != "POST" {
		return "", false
	}
	id, action, ok := strings.Cut(rest, "/")
	if !ok || action != "port" {
		return "", false
	}
	if _, err := workspace.ParseCommand([]string{"status", id}); err != nil {
		return "", false
	}
	return id, true
}

// Use the same in-memory inventory for the busy check and execution.
// No socket is opened and no port outside the lab is examined or reserved.
func (z *zoneSession) planPanel(a *panelRequest) ([]workspace.PanelStep, error) {
	id, ok := panelPortTarget(a.Method, a.Path)
	if !ok {
		return workspace.PlanPanel(a.Method, a.Path, a.Body)
	}
	return z.manager.PlanPortChange(id, a.Body)
}

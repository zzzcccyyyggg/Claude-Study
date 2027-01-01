package workspace

import (
	"os"
	"unicode/utf8"
)

const offlineAgentSetup = "usr/local/lib/workspace-mgr/setup"

// A missing configuration is common in a minimal export. Omit both optional
// fields together in that case. With a supplied configuration, empty arrays
// have the meaning of agents_of(): no observable agents for this workspace.
type offlineAgentReport struct {
	Agents       []AgentStatus `json:"agents"`
	AgentsBroken []string      `json:"agentsBroken"`
}

func offlineAgents(root *os.Root, rec Record, setupVersion int) *offlineAgentReport {
	raw, err := offlineOptional(root, offlineAgentSetup, "agents.conf", 64<<10)
	if err != nil || raw == nil || !utf8.Valid(raw) {
		return nil
	}
	report := &offlineAgentReport{Agents: []AgentStatus{}, AgentsBroken: []string{}}
	if setupVersion < 1 || rec.Role == Comm || rec.State == "destroyed" || !ValidHomeName(rec.User) {
		return report
	}
	entries := parseAgentTreeConfig(string(raw))
	if len(entries) == 0 {
		return report
	}
	// LoadNativeState validates the user. Never use rec.Home or other paths
	// received from a state file, or fall back to a host directory.
	home, err := offlineDir(root, "home/"+rec.User, false)
	if err != nil {
		return report
	}
	defer home.Close()
	info, err := home.Stat(".")
	if err != nil {
		return report
	}
	report.Agents = inspectConfiguredAgents(home, entries, agentTreeOwner(info))
	for _, agent := range report.Agents {
		if agent.State == "broken" {
			report.AgentsBroken = append(report.AgentsBroken, agent.ID)
		}
	}
	return report
}

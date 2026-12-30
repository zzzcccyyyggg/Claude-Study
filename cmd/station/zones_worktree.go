package main

import (
	"errors"
	"strings"

	"wscompute/orca"
)

// The operator selects a work account for the built-in pair at startup.
// Keep these options out of events, checkpoint history and imported queues.
type orcaLaunch struct {
	user, worktree string
	client         *orca.CLIProcess
	targets        *orca.TargetConfig
}

func parseOrcaOptions(args []string) (orcaLaunch, error) {
	var config orcaLaunch
	var file string
	invalid := errors.New("用法 -zones-orca 绝对路径 [-target-home /home/用户名] [-worktree 选择器 | -target-config 配置绝对路径]")
	if len(args)%2 != 0 {
		return config, invalid
	}
	for i := 0; i < len(args); i += 2 {
		key, value := args[i], args[i+1]
		switch key {
		case "-target-home":
			user, ok := strings.CutPrefix(value, "/home/")
			if !ok || user == "" || config.user != "" {
				return orcaLaunch{}, invalid
			}
			got, e := orca.ResolveWorktree("ws01", value, "")
			if e != nil || got != "path:"+value {
				return orcaLaunch{}, invalid
			}
			config.user = user
		case "-target-config":
			if file != "" || value == "" || config.worktree != "" {
				return orcaLaunch{}, invalid
			}
			file = value
		case "-worktree":
			if file != "" || config.worktree != "" || !orca.ValidWorktree(value) {
				return orcaLaunch{}, invalid
			}
			config.worktree = value
		default:
			return orcaLaunch{}, invalid
		}
	}
	if config.user == "ws01" {
		config.user = ""
	}
	if file != "" {
		var err error
		config.targets, err = readOrcaTargets(file, config.user)
		if err != nil {
			return orcaLaunch{}, err
		}
	}
	return config, nil
}

// A communication account and its target may have different Unix users.
// Use the same owner the manager uses when rendering target-home.
func (z *zoneSession) assistantTarget(agent, thread string) (selector, source string, err error) {
	if z.cli != nil {
		if !z.cliBound() {
			return "", "", errNoTurn
		}
		if c := z.cli.targets; c != nil {
			selector, e := c.Select(agent, thread)
			if e != nil {
				return "", "", e
			}
			return selector, c.Source(agent, thread), nil
		}
		return z.cli.selector, z.cli.source, nil
	}
	if x := z.loop.connection; x != nil {
		if !x.active.Ready || x.active.Workspace != z.work || !z.manager.ValidTarget(z.comm) {
			return "", "", errNoTurn
		}
		c := x.active.Targets
		if thread == "" {
			return "", "", errNoTurn
		}
		tree, e := c.Select(agent, thread)
		if spec, ok := c.Chat(agent); ok && thread == "ext-"+agent && spec.Mode == "attach" {
			if e != nil {
				for _, pane := range z.terminalTrees {
					if pane.thread == thread && pane.agent == agent && pane.engine == spec.Engine {
						tree = pane.selector
						break
					}
				}
			}
			return tree, "attach", nil
		}
		return tree, c.Source(agent, thread), e
	}
	return z.resolveAssistantTarget("")
}

func (z *zoneSession) resolveAssistantTarget(override string) (selector, source string, err error) {
	target, ok := z.manager.Get(z.work)
	if !ok || !z.manager.ValidTarget(z.comm) {
		return "", "", errNoTurn
	}
	selector, err = orca.ResolveWorktree(z.work, "/home/"+target.User, override)
	if err != nil {
		return "", "", err
	}
	switch {
	case override != "":
		source = "worktree"
	case target.User != z.work:
		source = "target-home"
	default:
		source = "workspace"
	}
	return selector, source, nil
}

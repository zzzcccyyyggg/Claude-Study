package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"wscompute/orca"
)

var errTargetsFile = errors.New("无法读取本地目标配置")

// Only the operator can nominate this file at startup. Read one bounded
// snapshot. Neither the path nor the JSON enters a message or a checkpoint.
func readOrcaTargets(name, user string) (*orca.TargetConfig, error) {
	const limit = 64 << 10
	name = filepath.FromSlash(name)
	if !filepath.IsAbs(name) || filepath.Clean(name) != name ||
		runtime.GOOS == "windows" && (len(filepath.VolumeName(name)) != 2 || strings.Contains(name[2:], ":")) {
		return nil, errTargetsFile
	}
	for dir := filepath.Dir(name); ; dir = filepath.Dir(dir) {
		info, e := os.Lstat(dir)
		if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errTargetsFile
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	before, err := os.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() < 1 || before.Size() > limit {
		return nil, errTargetsFile
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, errTargetsFile
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) || !info.Mode().IsRegular() {
		return nil, errTargetsFile
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) != before.Size() {
		return nil, errTargetsFile
	}
	after, err := f.Stat()
	if err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return nil, errTargetsFile
	}
	home := ""
	if user != "" {
		home = "/home/" + user
	}
	config, err := orca.ParseTargetConfig(raw, []string{"ws01"}, home)
	if err != nil {
		return nil, err
	}
	return &config, nil
}

// The roster names Claude as the initial private assistant. Only use the
// configured default when that target is absent from the primary table.
func (c orcaLaunch) primary() string {
	if c.targets != nil && !c.targets.HasPrimaryTarget("claude") {
		return c.targets.Default()
	}
	return "claude"
}

func (z *zoneSession) bindOrcaTargets(ctx context.Context, client *orca.CLIProcess, c orca.TargetConfig) error {
	if client == nil || c.Workspace() != z.work || !z.manager.ValidTarget(z.comm) {
		return errNoTurn
	}
	backend, err := orca.NewIsolatedBackendForTargets(c)
	if err != nil {
		return err
	}
	z.backend = backend
	z.cli = &zoneCLI{route: z.zoneRoute, allocation: z.allocation, work: z.work, comm: z.comm, targets: &c,
		call: func(p orca.Receipt, n orca.Transition, cmd string) (orca.Frame, error) {
			if p.Workspace != c.Workspace() {
				return orca.Frame{}, errNoTurn
			}
			selector, e := c.Select(p.Agent, p.Sender)
			if e != nil {
				return orca.Frame{}, e
			}
			bound, e := client.WithWorktree(selector)
			if e != nil {
				return orca.Frame{}, e
			}
			return bound.Call(ctx, p, n, cmd)
		}, interrupt: func(callCtx context.Context, p orca.Receipt, handle string) (bool, error) {
			if p.Workspace != c.Workspace() {
				return false, errNoTurn
			}
			selector, e := c.Select(p.Agent, p.Sender)
			if e != nil {
				return false, e
			}
			bound, e := client.WithWorktree(selector)
			if e != nil {
				return false, e
			}
			return bound.Interrupt(callCtx, p, handle)
		}}
	return nil
}

func (z *zoneSession) assistantTargetStatus(thread string) (row, error) {
	// Look up an existing roster entry. A syntactically valid title alone
	// cannot create a slot or make a retired entry inspectable.
	agent := ""
	if thread != "" {
		for _, peer := range z.wechat.PeerSlots() {
			for _, t := range z.wechat.DispatchTargets(peer.Name) {
				if t.Thread == thread {
					agent = t.Agent
				}
			}
		}
		if agent == "" {
			return nil, errNoTurn
		}
	} else if z.cli != nil && z.cli.targets != nil {
		return nil, errNoTurn
	}
	selector, source, e := z.assistantTarget(agent, thread)
	if e != nil {
		return nil, errNoTurn
	}
	out := row{"action": "assistant-status", "mode": "target", "workspace": z.work, "worktree": selector, "source": source}
	if thread != "" {
		out["thread"] = thread
	}
	return out, nil
}

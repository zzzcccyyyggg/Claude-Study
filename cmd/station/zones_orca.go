package main

import (
	"context"
	"errors"
	"io"

	"wscompute/orca"
	"wscompute/wxbridge"
)

type orcaCLIKey struct{}
type orcaCaller interface {
	Call(context.Context, orca.Receipt, orca.Transition, string) (orca.Frame, error)
}
type orcaInterrupter interface {
	Interrupt(context.Context, orca.Receipt, string) (bool, error)
}

// The executable is a process-level capability. No event, saved queue,
// imported host or panel operation can create one or change its target.
type zoneCLI struct {
	route            *zoneRoute
	allocation       uint32
	work, comm       string
	selector, source string
	targets          *orca.TargetConfig
	call             func(orca.Receipt, orca.Transition, string) (orca.Frame, error)
	interrupt        func(context.Context, orca.Receipt, string) (bool, error)
}

func runLocalOrca(ctx context.Context, args []string, r io.Reader, w io.Writer) error {
	if len(args) == 0 {
		return errors.New("请指定本地 Orca 的路径")
	}
	config, err := parseOrcaOptions(args[1:])
	if err != nil {
		return err
	}
	config.client, err = orca.NewCLIProcess(args[0])
	if err != nil {
		return errors.New("需指定可信的本地 Orca 可执行文件的绝对路径")
	}
	return runZones(context.WithValue(ctx, orcaCLIKey{}, config), r, w)
}

func (z *zoneSession) bindOrcaAt(ctx context.Context, client orcaCaller, override string) error {
	selector, source, err := z.resolveAssistantTarget(override)
	if err != nil {
		return err
	}
	bound := selector
	if source == "workspace" {
		bound = ""
	}
	backend, err := orca.NewIsolatedBackendAt(bound)
	if err != nil {
		return err
	}
	var interrupt func(context.Context, orca.Receipt, string) (bool, error)
	if process, ok := client.(*orca.CLIProcess); ok {
		if process == nil {
			return errNoTurn
		}
		boundProcess, e := process.WithWorktree(bound)
		if e != nil {
			return e
		}
		client = boundProcess
		interrupt = func(callCtx context.Context, p orca.Receipt, handle string) (bool, error) {
			return boundProcess.Interrupt(callCtx, p, handle)
		}
	}
	if interrupt == nil {
		if interrupter, ok := client.(orcaInterrupter); ok {
			interrupt = func(callCtx context.Context, p orca.Receipt, handle string) (bool, error) {
				return interrupter.Interrupt(callCtx, p, handle)
			}
		}
	}
	z.backend = backend
	z.cli = &zoneCLI{route: z.zoneRoute, allocation: z.allocation, work: z.work, comm: z.comm, selector: selector, source: source,
		call: func(p orca.Receipt, n orca.Transition, cmd string) (orca.Frame, error) {
			return client.Call(ctx, p, n, cmd)
		}, interrupt: interrupt}
	return nil
}

func (z *zoneSession) cliBound() bool {
	c := z.cli
	return c != nil && z.zoneRoute != nil && z.zoneRoute == c.route && z.allocation == c.allocation &&
		z.work == c.work && z.comm == c.comm && !z.replaying && z.history == nil && z.store == nil
}

func cliEvent(q zoneInput) bool {
	return q.Op != "backend" && q.Backend == nil && q.Op != "act" && (q.Answer == "" || q.Op == "bridge-pause") &&
		(q.Assistant == nil || *q.Assistant == (assistantInput{})) && (q.Tick == nil || q.Tick.Collect == nil) &&
		q.Mode != "close-failed" && q.Mode != "interrupt-failed" && q.Mode != "probe-failed"
}

func (t *zoneTurn) managed() bool { return t.synthetic || t.viaCLI }

func (z *zoneSession) orcaFrame(p orca.Receipt, t *zoneTurn, n orca.Transition) (orca.Frame, error) {
	if !z.cliBound() || !z.canObserve(t) || p.Position != 1 || p.ID != t.id || p.Workspace != z.work ||
		p.Session != t.session || t.synthetic || t.manualBackend {
		return orca.Frame{}, errNoTurn
	}
	if n.Next == "open" {
		return orca.Frame{Kind: "open", Mode: "own", Retry: n.Retry}, nil
	}
	if z.terminalOwners[p.Session] != t.peer || n.Handle != "" && z.backend.OwnedHandle(p.Session) != n.Handle {
		return orca.Frame{}, errNoTurn
	}
	return z.cli.call(p, n, t.choice.Command())
}

// Only a fresh, same-owner model change may close this binding. Revocation
// and host replacement drop local access without issuing a terminal command.
func (z *zoneSession) closeOrca(session string, r wxbridge.Result) bool {
	if !z.cliBound() || z.terminalOwners[session] != r.Peer || !z.authorized(&zoneTurn{work: z.work, peer: r.Peer, member: r.Sender}) || z.hasReady(r.Thread) {
		return false
	}
	h := z.backend.OwnedHandle(session)
	if h == "" {
		return false
	}
	p := orca.Receipt{Session: session, Agent: r.Agent, Workspace: z.work, Sender: r.Thread}
	list, err := z.cli.call(p, orca.Transition{Next: "list"}, r.Agent)
	if err != nil || list.Kind != "list" {
		return false
	}
	v := orca.DecodeEnvelope("list", list.Envelope)
	found := false
	for _, pane := range v.Terminals {
		if pane.Handle != h {
			continue
		}
		if found || !pane.Connected || pane.Title != r.Thread || !z.backend.MatchesTarget(session, z.work, r.Agent, r.Thread, pane.Worktree) {
			return false
		}
		found = true
	}
	if v.Why != "" || !found {
		return false
	}
	f, err := z.cli.call(p, orca.Transition{Next: "close", Handle: h}, r.Agent)
	return err == nil && f.Handle == h && f.CLIClosed()
}

// A network failure during send is different from a failed list or read.
// Retry only with a usable idempotency key, never by resending the body
// as a fresh request. A conflicting receipt is also inconclusive.
func uncertainSend(p orca.Receipt, f orca.Frame, n orca.Transition) bool {
	if f.Kind != "send" || f.Handle != n.Handle || f.Retry != n.Retry {
		return true
	}
	v := orca.DecodeEnvelope("send", f.Envelope)
	if n.Retry != "" && (v.Retry != "" && v.Retry != n.Retry || v.RequestID != "" && v.RequestID != n.Retry) {
		return true
	}
	if v.Retry != "" {
		n.Retry = v.Retry
		if _, err := orca.CLIPlanFor(p, n, p.Agent); err != nil {
			return true
		}
	}
	switch v.Why {
	case "unreachable", "busy", "blocked":
		return v.Retry == "" && n.Retry == ""
	}
	return false
}

func (z *zoneSession) uncertainOrca(t *zoneTurn) orca.Transition {
	// Called synchronously on the claimed queue head, before Confirm.
	if err := z.queue.Fail(t.id, "internal", ""); err != nil {
		z.workerFault = true
	}
	// A late answer on this pane must not be mistaken for a response
	// to the following request. Do not close an uncertain submission.
	z.backend.Relaunch(t.session, false)
	z.fixture.Relaunch(t.session, false)
	delete(z.terminalOwners, t.session)
	t.dispatch.failure = "无法确认终端是否收到这条消息。为避免重复提交，请先在 Orca 中核对。"
	t.inputs, t.output, t.canCompute, t.stationAnswer = nil, nil, false, ""
	t.closeTransfer()
	z.completed(t, false)
	z.wechat.SetBusy(t.thread, z.hasReady(t.thread))
	return orca.Transition{Next: "failed", Reason: "send-uncertain"}
}

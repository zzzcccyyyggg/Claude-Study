package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"os/signal"
	"time"

	"wscompute/orca"
	"wscompute/station"
)

type assistantHost struct {
	worker   *lineWorker
	receipts map[string]string
	stats    orca.TerminalStats
}
type assistantWire struct {
	Call    *orca.TerminalRequest `json:"call,omitempty"`
	Session string                `json:"session,omitempty"`
	Release string                `json:"release,omitempty"`
}
type assistantResult struct {
	OK    bool
	Frame orca.Frame
	Stats orca.TerminalStats
}

func assistantWorker() error {
	signal.Ignore(os.Interrupt) // terminate via the controller's pipe
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		info, e := f.Stat()
		if e != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return errWorker
		}
	}
	var receiver orca.OfflineTerminals
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 4096), 10<<20)
	out := json.NewEncoder(os.Stdout)
	for in.Scan() {
		var q assistantWire
		if station.DecodeStrict(in.Bytes(), &q) != nil {
			return errWorker
		}
		var result assistantResult
		switch {
		case q.Call != nil && q.Session == "" && q.Release == "":
			frame, e := receiver.Call(*q.Call)
			result.OK = e == nil
			if e == nil {
				result.Frame = frame
			}
		case q.Call == nil && q.Session != "" && q.Release != "":
			result.OK = receiver.Release(q.Session, q.Release)
		default:
			return errWorker
		}
		result.Stats = receiver.Stats()
		if out.Encode(result) != nil {
			return errWorker
		}
	}
	return in.Err()
}

func (r *zoneRoute) closeAssistant() {
	if r.assistantHost != nil {
		r.assistantHost.worker.close()
		r.assistantHost = nil
	}
}

func (z *zoneSession) openAssistant() error {
	if z.assistantHost != nil && z.assistantHost.worker.connected() {
		return nil
	}
	z.closeAssistant()
	exe, e := os.Executable()
	if e != nil {
		return errWorker
	}
	cmd := exec.Command(exe, "-offline-assistant-worker")
	cmd.Env = workerEnvironment()
	w, e := startLines(cmd, 3<<20)
	if e != nil {
		return errWorker
	}
	z.assistantHost = &assistantHost{worker: w, receipts: map[string]string{}}
	return nil
}

// No assistant data, host tokens or path overrides in the process environment.
func workerEnvironment() []string {
	env := []string{"GOMAXPROCS=2"}
	for _, k := range []string{"SystemRoot", "WINDIR"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func (r *zoneRoute) releaseAssistant(t *zoneTurn) {
	h := r.assistantHost
	if h == nil || t == nil || h.receipts[t.session] != t.id {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var reply assistantResult
	if h.worker.call(ctx, assistantWire{Session: t.session, Release: t.id}, &reply) != nil || !reply.OK {
		r.closeAssistant()
		return
	}
	delete(h.receipts, t.session)
}

func (z *zoneSession) assistantFrame(p orca.Receipt, t *zoneTurn, n orca.Transition, a orca.AssistantInput) (orca.Frame, error) {
	if z.cli != nil {
		return z.orcaFrame(p, t, n)
	}
	anchor := ""
	if !z.legacyV34 && (n.Next == "wait" || n.Next == "probe" || n.Next == "after") {
		var err error
		p, anchor, err = t.terminal.ScreenInput(p, n)
		if err != nil {
			return orca.Frame{}, err
		}
	}
	if n.Next == "open" || !z.processes || z.replaying {
		return z.fixture.FrameForChat(p, n, a, t.choice.Agent)
	}
	if e := z.openAssistant(); e != nil {
		return orca.Frame{}, e
	}
	h := z.assistantHost
	resume := (n.Next == "wait" || n.Next == "probe" || n.Next == "after") && h.receipts[p.Session] == ""
	if resume {
		progress, ok := z.queue.Progress(p.ID)
		if !ok || progress.Phase != "sent" || !t.synthetic {
			return orca.Frame{}, orca.ErrConflict
		}
	}
	selector, _, err := z.assistantTarget(p.Agent, p.Sender)
	if err != nil {
		return orca.Frame{}, err
	}
	request, err := z.fixture.PrepareChat(p, n, t.choice.Command(), selector, t.choice.Agent, a, resume)
	if err != nil {
		return orca.Frame{}, err
	}
	if resume && anchor != "" {
		request.Resume = anchor
	}
	var reply assistantResult
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(request.Plan.TimeoutMS)*time.Millisecond)
	defer cancel()
	if h.worker.call(ctx, assistantWire{Call: &request}, &reply) != nil {
		z.closeAssistant()
		return orca.Frame{}, errWorker
	}
	frame := reply.Frame
	if !reply.OK {
		return orca.Frame{}, orca.ErrNotReady
	}
	if frame.Kind != n.Next || frame.Handle != n.Handle || frame.Retry != n.Retry || len(frame.Envelope) == 0 || reply.Stats.Calls != h.stats.Calls+1 {
		z.closeAssistant()
		return orca.Frame{}, errWorker
	}
	if n.Next == "create" {
		if e := z.fixture.BindCreated(p, frame); e != nil {
			z.closeAssistant()
			return orca.Frame{}, e
		}
	}
	if n.Next == "send" || resume {
		h.receipts[p.Session] = p.ID
	}
	h.stats = reply.Stats
	return frame, nil
}

package main

import (
	"reflect"
	"slices"
	"unicode/utf8"
)

// A local observation from an already submitted assistant turn. No command
// string is parsed from the chat, and argv can only select predefined operations.
type assistantPCInput struct {
	TreeEvents []pcTreeEvent `json:"tree_events,omitempty"`
	DeferGet   bool          `json:"defer_get,omitempty"`
	Handle     string        `json:"handle"`
	Thread     string        `json:"thread"`
	Origin     string        `json:"origin,omitempty"`
	Argv       []string      `json:"argv"`
}

// The first lookup station affects live wait/cancel availability only.
// A saved receipt already records the unique task and its actual owner.
type pcFirstHop struct{}

func (v *assistantPCInput) isScript() bool {
	return v != nil && len(v.Argv) >= 2 && (v.Argv[1] == "script" || len(v.Argv) >= 4 && v.Argv[1] == "--站" && v.Argv[3] == "script")
}

// Translate before reserving history space or marking the request in flight.
// The durable event is exactly the authorized compute/wait/cancel or select action.
// Replay consumes its recorded outcome and never repeats an external call.
func (z *zoneSession) assistantPC(q zoneInput) (zoneInput, error) {
	bad := func() (zoneInput, error) { return zoneInput{}, errNoTurn }
	v := q.PC
	if v == nil || !reflect.DeepEqual(q, zoneInput{Op: "assistant-pc", ID: q.ID, PC: v}) ||
		!validTreeEvents(v.TreeEvents) || v.TreeEvents != nil && z.legacyV32 ||
		!collectionLabel(q.ID) || !collectionLabel(v.Handle) || !collectionLabel(v.Thread) ||
		(v.Origin != "" && !collectionLabel(v.Origin)) || len(v.Argv) < 2 ||
		z.zoneRoute == nil || z.wechat == nil || !z.ingressReady() || z.legacyWorkflow {
		return bad()
	}
	count, budget := 80, 32<<10
	if z.vmEnabled && v.isScript() {
		// Up to 20 programs with 64 arguments each, plus separators,
		// program names, station selection and the batch options.
		count, budget = 20*66+8, (1<<20)+128
	}
	if len(v.Argv) > count {
		return bad()
	}
	size := 0
	for _, arg := range v.Argv {
		size += len(arg)
		if size > budget || !utf8.ValidString(arg) {
			return bad()
		}
	}
	t := z.turns[q.ID]
	if t == nil || !t.managed() || t.manualBackend || t.guest != nil || t.upload != nil ||
		t.thread != v.Thread || !z.canInspect(t) || z.terminalOwners[t.session] != t.peer ||
		!z.chatHandle(t, v.Handle) || sensitiveEvent(q) {
		return bad()
	}
	for _, p := range z.queue.Pending() {
		if p.ID != q.ID {
			continue
		}
		if p.Position != 1 || p.Workspace != z.work || p.Agent != t.agent || p.Session != t.session ||
			p.Sender != t.thread || z.collectionOrigin(p, t) != v.Origin {
			return bad()
		}
		next, err := z.backend.Next(z.queue, p.ID, &t.terminal, z.now)
		if err != nil || next.Next != "wait" || next.Handle != v.Handle || next.Delay != 0 {
			return bad()
		}
		cmd, err := parsePCInputs(v.Argv, t.inputs, true)
		if err != nil || v.DeferGet && cmd.Op != "wait" ||
			v.TreeEvents != nil && (cmd.Op != "pc-get" || !cmd.Recursive) {
			return bad()
		}
		switch cmd.Op {
		case "jobs", "select", "pc-stations", "pc-status", "pc-tasks":
			out := zoneInput{Op: cmd.Op, Slot: cmd.Slot}
			if cmd.JSON {
				out.Mode = "json"
			}
			return out, nil
		case "pc-script", "pc-exec", "pc-exec-cancel":
			return zoneInput{Op: cmd.Op, ID: t.id, Slot: cmd.Slot, Params: cmd.Params}, nil
		case "pc-ls", "pc-du", "pc-get", "pc-tool-wait":
			out := zoneInput{Op: cmd.Op, Slot: cmd.Slot, ID: t.id, Params: cmd.Params}
			if cmd.Recursive {
				if t.deferred != nil {
					return bad()
				}
				out.Mode = "tree"
				out.TreeEvents = slices.Clone(v.TreeEvents)
				if cmd.Force {
					out.Mode += "-f"
				}
				if cmd.Yes {
					out.Mode += "-yes"
				}
				return out, nil
			}
			if cmd.Op == "pc-get" && t.deferred != nil {
				if !cmd.ExplicitOut || cmd.Many || len(cmd.Params) != 2 || cmd.Params[0] != t.deferred.Path {
					return bad()
				}
				out.Mode = deferredMode
				return out, nil
			}
			if cmd.Many {
				out.Mode = "many"
				if cmd.Yes {
					out.Mode = "many-yes"
				}
			}
			if cmd.JSON {
				out.Mode = "json"
			}
			return out, nil
		case "pc-port", "pc-toolchain", "pc-sync", "pc-put", "pc-mv", "pc-rm", "pc-vm-put", "pc-vm-get", "pc-vm-stop":
			if !t.canCompute || t.job != nil || t.stationAnswer != "" || t.stationJobID != "" {
				return bad()
			}
			out := zoneInput{Op: cmd.Op, Slot: cmd.Slot, ID: t.id, Params: cmd.Params}
			if cmd.DryRun {
				out.Mode = "dry"
			}
			if cmd.WithGit {
				out.Mode += "git"
			}
			if cmd.Yes {
				out.Mode = "yes"
			}
			if cmd.Force {
				out.Mode = "f"
			}
			if cmd.Recursive {
				out.Mode += "r"
			}
			return out, nil
		case "compute", "pc-run", "pc-image-batch":
			if !t.canCompute || t.job != nil || t.stationAnswer != "" {
				return bad()
			}
			out := zoneInput{Op: cmd.Op, ID: t.id, Task: cmd.Task, Params: cmd.Params, Slot: cmd.Slot}
			if cmd.Background {
				out.Mode = "background"
			}
			return out, nil
		case "wait", "cancel":
			if t.job == nil || !t.job.viaBackend || z.findStationJob(cmd.Job) != t {
				return bad()
			}
			if cmd.Slot != 0 {
				if _, err := z.manager.SelectStation(t.work, cmd.Slot); err != nil {
					return bad()
				}
			}
			out := zoneInput{Op: cmd.Op, ID: cmd.Job, Slot: cmd.Slot}
			if v.DeferGet {
				if !canDeferStation(t) {
					return bad()
				}
				out.Mode = deferredMode
			}
			return out, nil
		}
	}
	return bad()
}

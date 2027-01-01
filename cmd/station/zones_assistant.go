package main

import (
	"reflect"
	"wscompute/orca"
)

// In the offline driver observations are caller-provided data. A fixed task
// result may be read back only on the request that ran that task.
type assistantInput struct {
	orca.AssistantInput
	UseResult bool `json:"use_result,omitempty"`
}

func (a assistantInput) resolve(t *zoneTurn) (orca.AssistantInput, error) {
	if a.UseResult {
		if t.stationAnswer == "" || a.AssistantInput != (orca.AssistantInput{}) {
			return orca.AssistantInput{}, errNoTurn
		}
		a.Answer = t.stationAnswer
	}
	if a.Validate() != nil {
		return orca.AssistantInput{}, errNoTurn
	}
	return a.AssistantInput, nil
}

func (z *zoneSession) splitReply(text string, t *zoneTurn) ([]string, bool) {
	if t.dispatch.failure != "" {
		text = t.dispatch.failure
	}
	if z.legacyStorage || t.legacySplit {
		return orca.SplitV5(text, t.agent, t.member)
	}
	if z.legacyReply || t.legacyReply {
		if t.outboxName != "" {
			return orca.SplitArchivedV11(text, t.agent, t.member, t.outboxName)
		}
		return orca.SplitV11(text, t.agent, t.member)
	}
	return orca.SplitArchived(text, t.agent, t.member, t.outboxName)
}

func (z *zoneSession) backendStep(t *zoneTurn, f orca.Frame, collecting bool) (orca.Transition, error) {
	if t == nil || t.job != nil || t.upload != nil || t.guest != nil {
		return orca.Transition{}, errNoTurn
	}
	if t.choice.Agent != "" && t.terminal.SetChatEngine(t.choice.Agent) != nil {
		return orca.Transition{}, errNoTurn
	}
	step := z.backend.Step
	if collecting {
		step = z.backend.StepCollect
		if z.legacyReply {
			step = z.backend.StepCollectV11
		}
	} else if z.legacyStorage {
		step = z.backend.StepV5
	} else if z.legacyReply {
		step = z.backend.StepV11
	}
	// A permanent error removes the request from the backend queue. Keep
	// the original question only for this call, for a screened failure gist.
	var question string
	if !z.legacyDispatch && f.Kind != "open" {
		for _, p := range z.queue.Pending() {
			if p.ID == t.id && p.Session == t.session && p.Sender == t.thread && p.Workspace == t.work {
				question = p.Text
				break
			}
		}
	}
	z.backend.SetLegacySubmittedText(z.legacyV34)
	next, e := step(z.queue, z.now, t.id, &t.terminal, f)
	if e != nil {
		return orca.Transition{}, e
	}
	if next.Next == "failed" || f.Kind == "send" && next.Next == "wait" {
		t.retryAgent = nil
	}
	if f.Kind == "open" {
		if z.terminalOwners == nil {
			z.terminalOwners = map[string]string{}
		}
		z.terminalOwners[t.session] = t.peer
		if z.cli == nil {
			if selector, _, err := z.assistantTarget(t.agent, t.thread); err == nil {
				if z.terminalTrees == nil {
					z.terminalTrees = make(map[string]terminalTree)
				}
				tree := terminalTree{agent: t.agent, thread: t.thread, selector: selector, engine: t.choice.Agent}
				if t.chat != nil {
					tree.attach = t.chat.attach
				}
				z.terminalTrees[t.session] = tree
			}
		}
	}
	z.fixture.ObserveTerminal(&z.backend, &t.terminal, f.Kind, next)
	z.backendProgress(t, f.Kind, next, collecting, question)
	if !t.managed() || f.Kind == "send" {
		t.canCompute = f.Kind == "send" && next.Next == "wait"
	}
	if t.managed() && next.Next == "wait" && next.Delay > 0 {
		t.canCompute = false
	}
	if next.Next == "failed" {
		t.output = nil
		t.closeTransfer()
	}
	if next.Next == "completed" || next.Next == "failed" {
		t.inputs = nil
		t.canCompute = false
		t.stationAnswer = ""
		z.wechat.SetBusy(t.thread, z.hasReady(t.thread))
	}
	return next, nil
}

func (z *zoneSession) canObserve(t *zoneTurn) bool {
	return z.canInspect(t) && t.job == nil && t.upload == nil && t.guest == nil
}

func (z *zoneSession) canInspect(t *zoneTurn) bool {
	if t != nil && t.scripts != nil && (z.manager.AuthorizeFiles(z.comm, t.work) != nil ||
		!z.manager.CanCollectScriptJob(z.comm, t.work, t.stationSlot)) {
		return false
	}
	return z.authorized(t) && (len(t.inputs) == 0 && t.output == nil && len(t.treeFiles) == 0 && t.decision == nil && t.deferred == nil || z.manager.AuthorizeFiles(z.comm, t.work) == nil)
}

func (z *zoneSession) assistantEvent(q zoneInput) (row, error) {
	// Preserve the original status response for clients comparing a
	// pending request across upgrades. Only the collection view needs a handle.
	collectView := q.Op == "assistant-status" && q.Mode == "collect"
	if z.legacyModel || z.wechat == nil || !z.ingressReady() || z.wechat.Mode() != "auto" ||
		(q.Mode != "" && !collectView && !(q.Op == "assistant-status" && q.Mode == "target")) || !reflect.DeepEqual(q, zoneInput{Op: q.Op, ID: q.ID, Assistant: q.Assistant, Mode: q.Mode}) {
		return nil, errNoTurn
	}
	if q.Op == "assistant-status" && q.Mode == "target" && q.Assistant == nil {
		return z.assistantTargetStatus(q.ID)
	}
	if q.Op == "assistant-status" && q.Assistant == nil && q.ID == "" {
		states := []row{}
		for _, p := range z.queue.Pending() {
			t := z.turns[p.ID]
			if !z.canInspect(t) {
				continue
			}
			state := row{"id": p.ID, "thread": p.Sender, "agent": p.Agent, "position": p.Position, "next": "queued", "synthetic": t.synthetic}
			if z.cli != nil {
				state["transport"] = "orca"
			}
			if u := t.upload; u != nil {
				if _, err := z.manager.RouteStation(z.comm, t.work, u.slot); err != nil {
					continue
				}
				state["next"], state["slot"], state["task"] = "resume-upload", u.slot, u.task
				state["can_compute"], state["has_result"] = false, false
				state["upload"] = u.receipt
				state["station_retained"] = u.owner != nil && u.owner == z.slots[u.slot] && !u.owner.disconnected()
			} else if t.job != nil {
				// A receipt is an observation, never a new poll. In particular a
				// terminal state on submit does not mean the file was collected.
				if !z.manager.CanCollectStationJob(z.comm, t.work, t.stationSlot) {
					continue
				}
				state["next"], state["can_compute"], state["has_result"] = "wait-station", false, false
				state["slot"], state["job"], state["task"], state["receipt_state"] = t.stationSlot, t.stationJobID, t.job.task, t.job.state
				if t.images != nil {
					state["jobs"] = t.images.outstanding()
				} else if t.scripts != nil {
					state["jobs"] = t.scripts.outstanding()
				}
			} else if next, e := z.backend.Next(z.queue, p.ID, &t.terminal, z.now); e == nil {
				state["next"] = next.Next
				state["delay"] = next.Delay
				if collectView && next.Next == "wait" && t.managed() && !t.manualBackend {
					state["handle"] = next.Handle
					if origin := z.collectionOrigin(p, t); origin != "" {
						state["origin"] = origin
					}
				}
				state["can_compute"] = t.canCompute
				state["has_result"] = t.stationAnswer != ""
				if t.deferred != nil {
					state["pending_get"], state["slot"], state["task"] = t.deferred.Path, t.stationSlot, t.stationTask
				}
			}
			states = append(states, state)
		}
		return row{"action": "assistant-status", "items": states}, nil
	}

	if q.Op != "assistant" || q.Assistant == nil {
		return nil, errNoTurn
	}
	a := *q.Assistant
	if z.legacyStorage && (a.Startup != "" || a.Wait != "") {
		return nil, errNoTurn
	}
	if q.ID == "" {
		if a != (assistantInput{}) {
			return nil, errNoTurn
		}
		return row{"action": "assistant", "items": z.dispatchHeads(nil)}, nil
	}
	for _, p := range z.queue.Pending() {
		if p.ID != q.ID {
			continue
		}
		t := z.turns[p.ID]
		if p.Position != 1 || !z.canObserve(t) {
			return nil, errNoTurn
		}
		spec, err := a.resolve(t)
		if err != nil {
			return nil, err
		}
		return z.assist(p, t, spec, false)
	}
	return nil, errNoTurn
}

// Freeze the queue heads first. A transition on one target must never
// cause a second request on that same target to be claimed in this round.
func (z *zoneSession) dispatchHeads(collect map[string]*bridgeCollection) []row {
	items := []row{}
	for _, p := range z.queue.Pending() {
		t := z.turns[p.ID]
		if p.Position != 1 || !z.canObserve(t) || t.manualBackend {
			continue
		}
		// An observation can only advance the referenced submission. It
		// never doubles as permission to submit or repeat this request.
		if v := collect[p.ID]; v != nil {
			if out, err := z.collectHead(p, t, v); err == nil {
				items = append(items, out)
			}
		} else if z.cli != nil || z.queue.Ready(p.ID) || t.retryAgent != nil {
			if out, err := z.assist(p, t, orca.AssistantInput{}, false); err == nil {
				items = append(items, out)
			}
		}
	}
	return items
}

// Run synchronous, local observations up to one externally visible wait.
// Do not poll in a tight loop or infer a reply from an elapsed timeout.
func (z *zoneSession) assist(p orca.Receipt, t *zoneTurn, a orca.AssistantInput, collecting bool) (row, error) {
	if t.manualBackend || t.session != p.Session || t.thread != p.Sender || t.work != p.Workspace || t.agent != p.Agent {
		return nil, errNoTurn
	}
	need, err := z.backend.Next(z.queue, p.ID, &t.terminal, z.now)
	if err != nil || need.Delay > 0 {
		return nil, errNoTurn
	}
	if t.retryAgent != nil {
		if _, ok := z.nativeRetryReady(t, need.Retry); !ok || need.Next != "open" || a != (orca.AssistantInput{}) {
			return nil, errNoTurn
		}
	}
	if z.cli != nil {
		if !z.cliBound() || a != (orca.AssistantInput{}) {
			return nil, errNoTurn
		}
		collecting = need.Next == "wait" || need.Next == "probe" || need.Next == "after"
	}
	if a.Startup != "" && need.Next != "open" && need.Next != "before" || a.Wait != "" && need.Next != "wait" {
		return nil, errNoTurn
	}
	if !z.legacyHost && need.Next == "open" {
		selector, _, e := z.assistantTarget(p.Agent, p.Sender)
		if e != nil {
			return nil, errNoTurn
		}
		if _, e := orca.PlanForChat(p, orca.Transition{Next: "send", Handle: "term_preflight"}, t.choice.Command(), selector, t.choice.Agent); e != nil {
			return nil, errNoTurn
		}
	}
	steps := []string{}
	signals := []string{}
	out := row{"action": "assistant", "id": p.ID, "choice": t.choice, "thread": p.Sender}
	done := func(next orca.Transition) (row, error) {
		if z.cli != nil {
			out["transport"] = "orca"
			if collecting && next.Next == "failed" && next.Reason == "no-terminal" {
				z.collectionExit(t, p.Text)
			}
		}
		out["next"], out["steps"], out["signals"] = next.Next, steps, signals
		if next.Delay > 0 {
			out["delay"] = next.Delay
		}
		if next.Reason != "" {
			out["reason"] = next.Reason
		}
		out["can_compute"], out["has_result"] = t.canCompute, t.stationAnswer != ""
		return out, nil
	}
	for range 12 {
		frame, e := z.assistantFrame(p, t, need, a)
		if z.cli != nil && need.Next == "send" {
			if e != nil || uncertainSend(p, frame, need) {
				return done(z.uncertainOrca(t))
			}
		}
		if e != nil {
			if e == errWorker {
				z.workerFault = true
			}
			break
		}
		frame = z.prepareChatFrame(t, frame)
		next, e := z.backendStep(t, frame, collecting)
		if e != nil {
			if z.cli != nil && need.Next == "send" {
				return done(z.uncertainOrca(t))
			}
			break
		}
		t.synthetic, t.viaCLI = z.cli == nil, z.cli != nil
		steps = append(steps, frame.Kind)
		if frame.Handle != "" {
			out["handle"] = frame.Handle
		}
		if next.Signal != "" {
			signals = append(signals, next.Signal)
		}
		if next.Delay > 0 || next.Next == "failed" || next.Next == "completed" || next.Next == "wait" && (frame.Kind != "send" || a == (orca.AssistantInput{})) {
			return done(next)
		}
		need = next
	}
	if len(steps) == 0 {
		return nil, errNoTurn
	}
	// The earlier successful transitions must remain in the transcript even
	// if a later synthetic screen cannot be read.
	out["incomplete"] = true
	return done(need)
}

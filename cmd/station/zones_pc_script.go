package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
)

const scriptTask = "受控程序"

// Only the temporary VM fixture supports script receipts. The unpacked tree
// and the verifier's jobs stay on the same live station. No file, body or
// argument is read from a chat message or copied into a durable event.
type pcScriptBatch struct {
	parent  string
	jobs    []pcScriptItem
	pending map[string]bool
}

type pcScriptItem struct {
	source string
	info   station.JobInfo
}

func (b *pcScriptBatch) find(id string) *pcScriptItem {
	for i := range b.jobs {
		if b.jobs[i].info.ID == id {
			return &b.jobs[i]
		}
	}
	return nil
}

func (b *pcScriptBatch) outstanding() []string {
	var jobs []string
	for _, item := range b.jobs {
		if b.pending[item.info.ID] {
			jobs = append(jobs, item.info.ID)
		}
	}
	return jobs
}

func (b *pcScriptBatch) next(t *zoneTurn) {
	t.job = nil
	for _, item := range b.jobs {
		if j := item.info; b.pending[j.ID] {
			t.stationJobID = j.ID
			t.job = &pendingStationJob{task: scriptTask, state: j.State, viaBackend: true}
			return
		}
	}
}

// A successful archive receipt is the delegation boundary. Even a well
// formed station-relative name from another request is out of scope.
func (s *localSlot) scriptInputs(t *zoneTurn, b station.ScriptBatch) bool {
	if s == nil || !s.vmEnabled || s.proxy != nil || s.disconnected() || t.stationJobID == "" {
		return false
	}
	f := s.folderFor(pcFolderRequest{Job: t.stationJobID, Request: t.id})
	if f.tree != "成果/unpacked-"+t.stationJobID || f.imageBatch {
		return false
	}
	for _, cmd := range b.Programs {
		if !strings.HasPrefix(cmd.Program, f.tree+"/") {
			return false
		}
	}
	st := s.gateway.LocalStatus()
	return st.Online && !st.Paused && slices.Contains(st.Effective, "script")
}

func (z *zoneSession) bindScripts(t *zoneTurn, b station.ScriptBatch, jobs []station.JobInfo) (*pcScriptBatch, error) {
	if len(jobs) == 0 || len(jobs) != len(b.Programs) {
		return nil, errSlotJob
	}
	v := &pcScriptBatch{parent: t.stationJobID, pending: map[string]bool{}}
	for i, j := range jobs {
		if station.ValidateLiteralJob(j) != nil || v.pending[j.ID] || j.ID == v.parent {
			return nil, errSlotJob
		}
		for _, other := range z.turns {
			if other.ownsStationJob(j.ID) {
				return nil, errSlotJob
			}
		}
		v.pending[j.ID] = true
		v.jobs = append(v.jobs, pcScriptItem{source: b.Programs[i].Program, info: j})
	}
	return v, nil
}

func (s *localSlot) submitScripts(ctx context.Context, b station.ScriptBatch, trace *labTask) ([]station.JobInfo, error) {
	// Quotes and backslashes expand in JSON. Check the actual wire frame
	// before handing off so an oversize request leaves the turn retryable.
	var body any = b
	if len(b.Programs) == 1 {
		body = b.Programs[0]
	}
	msg, err := proto.NewMsg("script", ^uint64(0), body)
	if err != nil || proto.WriteMsg(io.Discard, msg) != nil {
		return nil, errSlotJob
	}
	// A single script and a parallel batch use distinct wire bodies.
	// Only a pre-forward rate refusal may be retried.
	if len(b.Programs) == 1 {
		var j station.JobInfo
		err := s.nativeRequest(ctx, trace, "script", b.Programs[0], &j)
		return []station.JobInfo{j}, err
	}
	var v struct {
		Jobs []station.JobInfo `json:"jobs"`
	}
	err = s.nativeRequest(ctx, trace, "script", b, &v)
	return v.Jobs, err
}

func (z *zoneSession) pcScript(ctx context.Context, q zoneInput) (row, error) {
	t, n, err := z.pcFolderOwner(q)
	if err != nil || !z.vmEnabled || z.replaying || z.history != nil || z.store != nil ||
		t.scripts != nil || t.images != nil || t.member != "" || t.stationSlot != n || t.stationTask != "ZIP解包" ||
		t.stationAnswer == "" || t.canCompute || t.job != nil || t.output != nil || t.decision != nil ||
		!z.manager.CanCollectScriptJob(z.comm, t.work, n) || ctx.Err() != nil {
		return nil, errNoTurn
	}
	b, bg, err := pcScriptRequest(q.Params)
	s := z.slots[n]
	if err != nil || !s.scriptInputs(t, b) {
		return nil, errNoTurn
	}
	if !bg && s.guestHoldsQueue() {
		return nil, errQueueHeld
	}
	run, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	trace := new(labTask)
	jobs, err := s.submitScripts(run, b, trace)
	if errors.Is(err, gate.ErrLocalBusy) || errors.Is(err, errPCRate) || len(trace.Trace) == 0 {
		return nil, errNoTurn
	}
	// An ambiguous submission cannot be replayed. If the station cannot
	// identify every accepted job, retire this turn's submission right.
	group, check := z.bindScripts(t, b, jobs)
	if err != nil || check != nil {
		t.stationTask = scriptTask
		return z.finishStationTurn(t, true, row{"action": "failed", "task": scriptTask, "exit_code": 1, "fixture": true, "work": t.work, "slot": n, "id": t.id, "requests": trace.Trace},
			"受控程序提交结果无法确认，请核对任务清单。")
	}
	t.scripts, t.stationAnswer = group, ""
	for _, j := range jobs {
		z.remember(t, n, labTask{ID: j.ID, Task: j.Task, State: j.State})
	}
	group.next(t)
	out := pcReply("submitted", t.work, n, 0, "")
	out["id"], out["task"], out["fixture"] = t.id, scriptTask, true
	out["parallel"] = b.Parallel
	var lines []string
	// List the complete batch before following its first member.
	for _, item := range group.jobs {
		lines = append(lines, item.line(len(jobs) > 1))
	}
	if !bg {
		for i := range group.jobs {
			item := &group.jobs[i]
			if slotJobPending(item.info.State) {
				more, e := s.followScript(run, trace, item, "wait", len(jobs) > 1)
				if e != nil {
					// The receipt is still collectible. Never submit the batch again.
					out["exit_code"] = 1
					break
				}
				lines = append(lines, more...)
			}
			delete(group.pending, item.info.ID)
			if item.failed() {
				out["exit_code"] = 1
			}
		}
		group.next(t)
	}
	rows := make([]row, len(group.jobs))
	for i, item := range group.jobs {
		rows[i] = item.row()
	}
	out["stdout"], out["jobs"] = strings.Join(lines, "\n"), rows
	out["remaining"], out["requests"] = len(group.pending), trace.Trace
	if len(jobs) == 1 {
		out["job"] = jobs[0].ID
	}
	if len(group.pending) > 0 {
		return out, nil
	}
	out["action"] = "completed"
	if out["exit_code"] != 0 {
		out["action"] = "failed"
	}
	return z.finishStationTurn(t, true, out, group.answer())
}

func (z *zoneSession) pcScriptAction(ctx context.Context, t *zoneTurn, q zoneInput) (row, error) {
	b := t.scripts
	if b == nil || !b.pending[q.ID] || q.Mode != "" || (q.Op != "wait" && q.Op != "cancel") ||
		!z.vmEnabled || z.replaying || z.history != nil || z.store != nil || !z.canInspect(t) {
		return nil, errNoTurn
	}
	current, err := z.manager.SelectStation(t.work, q.Slot)
	if err != nil {
		return nil, errNoTurn
	}
	if first := z.slots[current.Slot]; current.Slot != t.stationSlot && (!current.Online || current.Expired || first != nil && first.disconnected()) {
		return nil, errNoTurn
	}
	item := b.find(q.ID)
	s := z.slots[t.stationSlot]
	if item == nil || s == nil || !s.vmEnabled || s.proxy != nil {
		return nil, errNoTurn
	}
	if s.disconnected() {
		if err := z.lostStationJob(t); err != nil {
			return nil, err
		}
		return row{"action": "lost", "state": "unknown", "id": t.id, "slot": t.stationSlot, "work": t.work, "job": q.ID}, nil
	}
	trace := new(labTask)
	run, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	lines, err := s.followScript(run, trace, item, q.Op, false)
	if errors.Is(err, errStillQueued) {
		return nil, errStillQueued
	}
	if err != nil {
		return nil, errNoTurn
	}
	out := pcReply("completed", t.work, t.stationSlot, 0, strings.Join(lines, "\n"))
	out["fixture"], out["id"], out["task"], out["requests"] = true, t.id, scriptTask, trace.Trace
	out["job"], out["source"], out["state"] = q.ID, item.source, item.info.State
	if q.Op == "cancel" {
		// Cancellation is an observation, not collection. A subsequent
		// wait is required even if the job has already terminated.
		out["action"] = "cancel"
	} else {
		delete(b.pending, q.ID)
		if item.failed() {
			out["action"], out["exit_code"] = "failed", 1
		}
		if item.info.State == "cancelled" {
			out["action"] = "cancelled"
		}
	}
	b.next(t)
	out["remaining"] = len(b.pending)
	if len(b.pending) != 0 {
		return out, nil
	}
	return z.finishStationTurn(t, true, out, b.answer())
}

func (s *localSlot) followScript(ctx context.Context, trace *labTask, item *pcScriptItem, op string, showName bool) ([]string, error) {
	var lines []string
	id := item.info.ID
	for {
		var next station.JobInfo
		err := s.nativeRequest(ctx, trace, op, station.TaskAction{ID: id}, &next)
		if errors.Is(err, errPCNotFound) {
			// A terminal record can age out of the bounded station queue.
			// Resolve this item only. A busy or unreachable station is retryable.
			next = station.JobInfo{ID: id, Task: scriptTask, State: "failed", Message: "算力站已无此任务，回执可能已过期"}
		} else if err != nil {
			return nil, err
		}
		if next.ID != id || station.ValidateLiteralJob(next) != nil {
			return nil, errSlotJob
		}
		if op == "wait" && next.State == "queued" && s.guestHoldsQueue() {
			return nil, errStillQueued
		}
		item.info = next
		line := item.line(showName)
		if len(lines) == 0 || lines[len(lines)-1] != line {
			lines = append(lines, line)
		}
		if op == "cancel" || !slotJobPending(next.State) {
			return lines, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

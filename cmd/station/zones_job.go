package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/workspace"
)

// Submission is not collection. Even a very short job may already be
// done in the initial response, while its output has yet to be verified.
type pendingStationJob struct {
	task, state string
	viaBackend  bool
}

func (r *zoneRoute) hasPendingJob() bool {
	for _, t := range r.turns {
		if t.job != nil || t.guest != nil {
			return true
		}
	}
	return false
}

// startStationJob only runs after the station accepted a fixed task.
func (z *zoneSession) startStationJob(t *zoneTurn, job labTask, via bool, out row) (row, error) {
	if !validSlotJob(job.ID, job.Task, job.State) || job.Text != "" || job.File != nil || len(job.Trace) == 0 || job.Trace[len(job.Trace)-1] != "run" {
		return nil, errRestore
	}
	for _, other := range z.turns {
		if other != t && other.ownsStationJob(job.ID) {
			return nil, errRestore
		}
	}
	t.job = &pendingStationJob{task: job.Task, state: job.State, viaBackend: via}
	t.canCompute = false
	out["action"], out["state"] = "submitted", job.State
	return out, nil
}

func (z *zoneSession) jobs(ctx context.Context, q zoneInput) (row, error) {
	return z.jobsFor(ctx, q, nil)
}

// An assistant may inspect only the job created by this exact turn. The
// general workspace view also retains older records from authorized peers.
func (z *zoneSession) jobsFor(ctx context.Context, q zoneInput, owner *zoneTurn) (row, error) {
	if z.legacyWorkflow || z.replaying || z.wechat == nil || !z.ingressReady() || z.wechat.Mode() != "auto" || !reflect.DeepEqual(q, zoneInput{Op: "jobs", Slot: q.Slot}) {
		return nil, errNoTurn
	}
	slot, err := z.manager.RouteStation(z.comm, z.work, q.Slot)
	if err != nil {
		return nil, err
	}
	visible := []station.JobSummary{}
	if s := z.slots[slot.Slot]; s != nil && (owner == nil || owner.stationSlot == slot.Slot && owner.stationJobID != "") {
		list, e := s.list(ctx)
		if e != nil {
			return nil, errNoTurn
		}
		for _, item := range list {
			if item.Task == scriptTask && (!z.manager.CanCollectScriptJob(z.comm, z.work, slot.Slot) || z.manager.AuthorizeFiles(z.comm, z.work) != nil) {
				continue
			}
			if owner != nil && !owner.ownsStationJob(item.ID) {
				continue
			}
			// The worker evicts completed records first. A running job can
			// outlive the compact history on a busy slot.
			if t := z.findStationJob(item.ID); t != nil {
				if (owner == nil || owner == t) && t.stationSlot == slot.Slot && t.job.task == item.Task && z.canInspect(t) {
					visible = append(visible, item)
				}
				continue
			}
			for _, v := range z.jobOwners {
				if v.slot != slot.Slot || v.id != item.ID || v.task != item.Task {
					continue
				}
				if owner != nil && (owner.job != nil && owner.images == nil && owner.scripts == nil || v.peer != owner.peer || v.member != owner.member) {
					break
				}
				if v.files && z.manager.AuthorizeFiles(z.comm, z.work) != nil {
					continue
				}
				if z.permitted(&zoneTurn{work: z.work, peer: v.peer, member: v.member}) {
					visible = append(visible, item)
				}
				break
			}
		}
	}
	if owner != nil {
		for _, item := range z.pcToolJobs(ctx, owner, slot.Slot) {
			visible = append(visible, station.JobSummary{ActiveJob: item})
		}
	}
	// Preserve the three-field structured view after filtering. Neither
	// archived output bodies nor another turn's details belong in this list.
	result := make([]proto.ActiveJob, len(visible))
	for i, item := range visible {
		result[i] = item.ActiveJob
	}
	out := row{"action": "jobs", "work": z.work, "slot": slot.Slot, "jobs": result}
	// Only render the authenticated turn's filtered list. The workspace
	// observation above remains a structured view, not a terminal command.
	if owner != nil {
		text, ok := pcSummaryLines(visible)
		if !ok {
			return nil, errNoTurn
		}
		out["stdout"], out["exit_code"] = text, 0
	}
	return out, nil
}

// Older cancellation records only carried the three active-job fields.
func pcActiveLines(jobs []proto.ActiveJob) (string, bool) {
	rows := make([]station.JobSummary, len(jobs))
	for i, j := range jobs {
		rows[i].ActiveJob = j
	}
	return pcSummaryLines(rows)
}

func pcSummaryLines(jobs []station.JobSummary) (string, bool) {
	if len(jobs) == 0 {
		return "还没有任务", true
	}
	lines := make([]string, 0, len(jobs))
	for _, j := range jobs {
		if !slotJobID.MatchString(j.ID) || j.Task == "" {
			return "", false
		}
		p := visibleTaskProgress(j.State, j.Step, j.Message)
		line, ok := p.line(labTask{ID: j.ID, Task: visibleJobField(j.Task, 80)})
		if !ok {
			return "", false
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), true
}

// Keep only compact ownership information. The station's job list may
// outlive the reply. A roster change must also retire the attribution.
type stationOwner struct {
	slot                   int
	id, task, peer, member string
	files                  bool
}

func (z *zoneSession) remember(t *zoneTurn, n int, j labTask) {
	if !validSlotJob(j.ID, j.Task, j.State) {
		return
	}
	t.stationSlot, t.stationJobID, t.stationTask = n, j.ID, j.Task
	z.jobOwners = append(z.jobOwners, stationOwner{n, j.ID, j.Task, t.peer, t.member, len(t.inputs) != 0})
	count := 0
	for i := len(z.jobOwners) - 1; i >= 0; i-- {
		if z.jobOwners[i].slot == n {
			count++
		}
		if count > station.FixedHistory {
			z.jobOwners = slices.Delete(z.jobOwners, i, i+1)
			break
		}
	}
}

// A busy station check is an observation. Do not contact a worker when
// restoring a successful, recorded switch. Existing fixture Jobs are
// checked independently by the workspace manager in both cases.
func (z *zoneSession) selectStation(ctx context.Context, n int) error {
	if !z.replaying && !z.legacyWorkflow {
		current, err := z.manager.SelectStation(z.work, 0)
		if err != nil {
			return err
		}
		mode, _, e := z.manager.StationInventory(z.work)
		if e != nil {
			return e
		}
		if n != current.Slot && mode == "single" && current.Online && !current.Expired {
			for _, r := range z.routes {
				if r.work != z.work {
					continue
				}
				if s := r.slots[current.Slot]; s != nil {
					jobs, e := s.list(ctx)
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if e == nil && slices.ContainsFunc(jobs, func(v station.JobSummary) bool { return slotJobPending(v.State) }) {
						return workspace.ErrState
					}
				}
			}
		}
	}
	return z.manager.UseStation(z.work, n)
}

func (z *zoneSession) findStationJob(id string) *zoneTurn {
	if !slotJobID.MatchString(id) {
		return nil
	}
	var found *zoneTurn
	for _, t := range z.turns {
		if t.job != nil && (t.scripts != nil && t.scripts.pending[id] || t.images != nil && t.images.pending[id] ||
			t.scripts == nil && t.images == nil && t.stationJobID == id) {
			if found != nil {
				return nil
			}
			found = t
		}
	}
	return found
}

// Follow the reference wait loop without resubmitting a task. A context
// timeout leaves the receipt collectable. A failed check never publishes
// bytes. Replaying the observation must use the stored result only.
func (z *zoneSession) stationAction(ctx context.Context, q zoneInput) (row, error) {
	interrupt := q.Mode == "interrupt-download" && q.Op == "wait"
	deferGet := q.Op == "wait" && q.Mode == deferredMode
	if z.legacyWorkflow || q.Mode != "" && !interrupt && !deferGet || !reflect.DeepEqual(q, zoneInput{Op: q.Op, ID: q.ID, Mode: q.Mode}) {
		return nil, errNoTurn
	}
	t := z.findStationJob(q.ID)
	// Script receipts require the original assistant handle and turn.
	if t != nil && t.scripts != nil {
		return nil, errNoTurn
	}
	if !z.authorized(t) || !z.manager.CanCollectStationJob(z.comm, t.work, t.stationSlot) ||
		(len(t.inputs) > 0 && z.manager.AuthorizeFiles(z.comm, t.work) != nil) {
		return nil, errNoTurn
	}
	if deferGet && (!canDeferStation(t) || z.manager.AuthorizeFiles(z.comm, t.work) != nil) {
		return nil, errNoTurn
	}
	p := t.job
	cancelLine := q.Op == "cancel"
	var job labTask
	var failed bool
	if z.replaying {
		if z.outcome == nil {
			return nil, errRestore
		}
		job, failed, cancelLine = z.outcome.Job, z.outcome.Failed, z.outcome.CancelLine
		z.outcome = nil
	} else {
		// pc checks the selected station first. Only "notfound" can
		// fall through to another station. Attribution lets us skip a
		// negative lookup, but an offline first hop is not a miss.
		firstSlot, _ := ctx.Value(pcFirstHop{}).(int)
		current, selectionErr := z.manager.SelectStation(t.work, firstSlot)
		if selectionErr != nil {
			return nil, errNoTurn
		}
		if current.Slot != t.stationSlot {
			first := z.slots[current.Slot]
			if !current.Online || current.Expired || first != nil && first.disconnected() {
				return nil, errors.New("当前选择的算力站离线，请恢复连接或切换到原站后重试。")
			}
		}
		s := z.slots[t.stationSlot]
		if s == nil {
			return nil, errNoTurn
		}
		run, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		var err error
		if q.Op == "cancel" {
			job, err = s.cancel(run, q.ID)
			if err != nil {
				return nil, errNoTurn
			}
		} else {
			if deferGet {
				run = context.WithValue(run, deferFixedGet{}, true)
			}
			if interrupt {
				run = context.WithValue(run, receiveInterrupt{}, true)
			}
			traces := []string{}
			var steps []taskProgress
			for {
				job, err = s.wait(run, q.ID)
				traces = append(traces, job.Trace...)
				if job.Receipt != nil {
					steps = mergeProgress(steps, job.Receipt.Progress)
				} else if job.WaitInfo != nil {
					steps = mergeProgress(steps, job.WaitInfo.Progress)
				}
				if run.Err() != nil {
					return nil, run.Err()
				}
				// A refusal of wait, get or a download lane says nothing
				// about the task. Keep its receipt and any checked blocks.
				if errors.Is(err, gate.ErrLocalBusy) {
					return nil, gate.ErrLocalBusy
				}
				if gate.IsLocalDisconnect(err) && !s.disconnected() && job.State == "done" && job.File == nil && job.ID == q.ID && job.Task == p.task {
					// The job remains collectible. Do not submit it again or materialize
					// a new receipt while only a subset of the output is available.
					return row{"action": "interrupted", "job": q.ID, "id": t.id, "slot": t.stationSlot, "work": t.work, "task": p.task, "requests": traces,
						"saved_blocks": job.Saved, "saved_bytes": job.SavedBytes, "receiver_process": job.ReceiverProcess}, nil
				}
				if err != nil {
					failed = true
					job = labTask{ID: q.ID, Task: p.task, State: "failed", ResultTooLarge: job.ResultTooLarge}
					break
				}
				if !slotJobPending(job.State) {
					break
				}
				if job.State == "queued" && s.guestHoldsQueue() {
					return nil, errStillQueued
				}
				select {
				case <-run.Done():
					return nil, run.Err()
				case <-time.After(time.Second):
				}
			}
			job.Trace = traces
			if job.Receipt != nil {
				job.Receipt.Progress = steps
				job.Receipt.limitPreview()
				if !job.taskOutput(nil, false) {
					failed = true
					job = labTask{ID: q.ID, Task: p.task, State: "failed", Trace: traces}
				}
			}
			if job.WaitInfo != nil {
				job.WaitInfo.Progress = steps
				if preview := job.WaitInfo.receipt(job); preview != nil {
					preview.limitPreview()
					job.WaitInfo.Query, job.WaitInfo.Counts = preview.Query, preview.Counts
				}
			}
		}
		snap := s.lastStatus()
		region := s.region
		job.Status, job.Region = &snap, &region
		if z.history != nil {
			z.outcome = &recordedJob{Job: job, Failed: failed, CancelLine: cancelLine}
		}
	}

	if deferGet && !validDeferredWait(job, failed) || !deferGet && job.Deferred != nil {
		return nil, errRestore
	}
	if job.ID != q.ID || job.Task != p.task || !validSlotJob(job.ID, job.Task, job.State) ||
		(q.Op == "cancel" && (failed || job.File != nil || job.Text != "")) ||
		(q.Op == "wait" && slotJobPending(job.State)) ||
		(job.State != "done" && (job.File != nil || job.Text != "")) {
		return nil, errRestore
	}
	if job.Status != nil {
		z.captureStation(t.work, t.stationSlot, job.Status)
	}
	out := row{"id": t.id, "work": t.work, "job": job.ID, "slot": t.stationSlot, "task": job.Task, "state": job.State, "requests": job.Trace}
	if !job.taskOutput(out, false) {
		return nil, errRestore
	}
	if job.ReceiverProcess {
		out["receiver_process"] = true
		out["resumed_blocks"] = job.Reused
	}
	if q.Op == "cancel" {
		// Acknowledging a cancellation never consumes the wait receipt.
		// Validate before touching the live turn, including batch progress.
		if !z.legacyV30 {
			if !cancelLine || !job.cancelOutput(out) {
				return nil, errRestore
			}
		} else if cancelLine {
			text, ok := pcActiveLines([]proto.ActiveJob{{ID: job.ID, Task: job.Task, State: job.State}})
			if !ok {
				return nil, errRestore
			}
			out["stdout"], out["exit_code"] = text, 0
		}
		if t.images != nil {
			t.images.cancelled(t, job)
			out["remaining"] = len(t.images.pending)
		} else {
			p.state = job.State
		}
		out["action"] = "cancel"
		return out, nil
	}
	if s := z.slots[t.stationSlot]; s != nil {
		s.forget(job.ID)
	}
	if !z.legacyStorage && failed && job.Status != nil && !job.Status.Online {
		if err := z.lostStationJob(t); err != nil {
			return nil, err
		}
		out["action"] = "lost"
		out["state"] = "unknown"
		return out, nil
	}
	if t.images != nil {
		return z.pcImageWait(ctx, t, job, failed, out)
	}
	t.job = nil
	out["action"] = "completed"
	if job.Region != nil {
		out["region"] = *job.Region
	}
	text := job.Text
	switch {
	case job.State == "cancelled":
		out["action"] = "cancelled"
		text = "算力任务已取消。"
	case failed || job.State != "done":
		out["action"] = "failed"
		text = stationFailure(job, out)
	case job.Deferred != nil:
		// The assistant has a station path, not workspace attachment bytes.
		// Keep use_result unavailable until an explicit get succeeds.
		t.deferred = job.Deferred
		t.inputs, t.canCompute = nil, false
		out["path"], out["result"] = job.Deferred.Path, job.Text
		out["stdout"], out["exit_code"] = job.WaitInfo.stdout(job), 0
		if job.Deferred.Bytes >= 0 {
			out["size"] = job.Deferred.Bytes
		}
		return out, nil
	case job.File != nil && z.publish(t, job.File) != nil:
		out["action"] = "failed"
		text = "文件未能发布到当前会话。"
	}
	return z.finishStationTurn(t, p.viaBackend, out, text)
}

// The local station and its private file area are ephemeral. A lost
// process cannot prove that an accepted task stopped or finished.
func (z *zoneSession) lostStationJob(t *zoneTurn) error {
	text := "站端任务已提交，但连接中断，结果未知。请核对后再提交。"
	if t.scripts != nil && t.job == nil {
		text = "原算力站已移除，已停止交付受控程序结果。"
	}
	if t.guest != nil {
		text = "原算力站已移除，不能从新站点取回该附件。"
		t.guest = nil
	}
	if t.upload != nil {
		text = "原算力站已移除，附件上传已停止，任务未提交。"
	}
	// Only a successful wait proves the workspace actually received the
	// image. A terminal submission alone cannot reconstruct its bytes.
	if t.images != nil {
		var saved []*labFile
		for _, j := range t.images.jobs {
			if j.File != nil && !t.images.pending[j.ID] && validPCImageFile(j) {
				saved = append(saved, j.File)
			}
		}
		if len(saved) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if !z.pcMemberSpace(t, saved) || z.publishPCMembers(ctx, t, saved) != nil {
				return errNoTurn
			}
			text = fmt.Sprintf("已核对并保留 %d 张图片。另有 %d 张图片未收取，连接中断，结果未知。请核对后再提交。", len(saved), len(t.images.pending))
		}
	}
	if e := z.queue.Complete(t.id, text); e != nil {
		return e
	}
	z.completed(t, false)
	if t.output == nil {
		t.closeTransfer()
	}
	t.inputs, t.job, t.upload, t.images, t.scripts = nil, nil, nil, nil, nil
	t.canCompute = false
	z.wechat.SetBusy(t.thread, z.hasReady(t.thread))
	return nil
}

// A partial allocation teardown can also retire all channels of one
// communication route without deleting its paired workspace.
func (z *zoneSession) stationDisconnected(id string, slot int) {
	selected := z.zoneRoute
	defer func() { z.zoneRoute = selected }()
	for _, r := range z.routes {
		if r.work != id && r.comm != id {
			continue
		}
		z.zoneRoute = r
		for _, id := range slices.Sorted(maps.Keys(r.turns)) {
			t := r.turns[id]
			// Explicit removal retires the binding even if that slot number is reused.
			if t.deferred != nil && (slot == 0 || t.stationSlot == slot) {
				t.deferred = nil
			}
			if t.guest != nil && (slot == 0 || t.guest.slot == slot) || (t.job != nil || t.scripts != nil) && (slot == 0 || t.stationSlot == slot) ||
				t.upload != nil && (slot == 0 || t.upload.slot == slot) {
				if err := z.lostStationJob(t); err != nil {
					z.fenced = true
				}
			}
		}
		r.jobOwners = slices.DeleteFunc(r.jobOwners, func(v stationOwner) bool { return slot == 0 || slot == v.slot })
	}
}

func validBackground(q zoneInput) bool {
	return q.Task != "" && (q.Mode == "" || q.Mode == "background" || q.Mode == "interrupt-upload") && reflect.DeepEqual(q, zoneInput{Op: q.Op, ID: q.ID, Task: q.Task, Slot: q.Slot, Mode: q.Mode, Params: q.Params})
}
func stationFailure(job labTask, out row) string {
	if job.ResultTooLarge {
		out["reason"] = "result-capacity"
		return "算力站已完成任务，但本次会话的剩余容量不足，未下载成果。"
	}
	return "算力任务未完成，请检查输入和算力站状态。"
}

func (rec zoneRecord) validOutcome() bool {
	q := rec.Request
	if q.TreeEvents != nil && (rec.Revision < 33 || !validPCTreeRequest(q)) {
		return false
	}
	if q.Op == "pc-get" {
		if !rec.validPCDownloadStatus() {
			return false
		}
		// Validate the original receipt shape separately. Only the outer
		// outcome can carry one measurement, never an individual member.
		body := *rec.Outcome
		body.Job.Status = nil
		rec.Outcome = &body
	}
	if o := rec.Outcome; o != nil {
		if rec.Revision >= 31 && q.Op == "cancel" {
			if !o.CancelLine || o.Failed || !o.Job.cancelOutput(nil) {
				return false
			}
		} else if o.Job.Cancel != nil {
			return false
		}
		if slices.ContainsFunc(o.Members, func(j labTask) bool { return j.Cancel != nil }) {
			return false
		}
		if o.Tree != nil {
			return rec.Revision >= 28 && validTreeOutcome(q, o, rec.Revision)
		}
		if o.CancelLine && (rec.Revision < 18 || q.Op != "cancel") {
			return false
		}
		if slices.ContainsFunc(o.Members, func(j labTask) bool { return j.Receipt != nil }) {
			return false
		}
		if r := o.Job.Receipt; r != nil && rec.Revision < 40 && (!tableTask(o.Job.Task) && !archiveTask(o.Job.Task) ||
			slices.ContainsFunc(r.Progress, func(p taskProgress) bool { return p.Repeat != 0 })) {
			return false
		}
		if o.Job.Receipt != nil && (rec.Revision < 18 || o.Failed || q.Op != "act" && q.Op != "compute" && q.Op != "wait" || !o.Job.taskOutput(nil, q.Mode == "background")) {
			return false
		}
		if o.Job.Receipt != nil && o.Job.Receipt.TransferLimited && (o.Job.Status == nil || o.Job.Region == nil ||
			(q.Op == "wait") != (o.Job.Trace[0] == "wait")) {
			return false
		}
	}
	if q.Mode == deferredMode {
		return rec.validDeferred()
	}
	if o := rec.Outcome; o != nil && (o.Job.WaitInfo != nil || o.Job.Deferred != nil || slices.ContainsFunc(o.Members, func(j labTask) bool { return j.Deferred != nil || j.WaitInfo != nil })) {
		return false
	}
	if q.Op == "pc-image-batch" {
		return rec.Revision >= 13 && validPCImages(q, rec.Outcome)
	}
	if rec.Outcome != nil && (rec.Outcome.ImageStates != nil || rec.Outcome.Job.ReadyImage != nil || slices.ContainsFunc(rec.Outcome.Members, func(j labTask) bool { return j.ReadyImage != nil })) {
		return false
	}
	if rec.Outcome != nil && rec.Outcome.Members != nil {
		return rec.Revision >= 13 && q.Op == "pc-get" && validPCBatch(q, rec.Outcome, rec.Revision < 14)
	}
	if q.Op == "pc-get" {
		return q.Mode == "" && rec.Revision >= 9 && rec.Outcome != nil && !rec.Outcome.Failed && validPCMember(q, rec.Outcome.Job, rec.Revision < 14)
	}
	if o := rec.Outcome; o != nil && o.Job.Upload != nil && (rec.Revision < 9 || q.Op != "act" && q.Op != "compute") {
		return false
	}
	if o := rec.Outcome; o != nil && o.Job.ResultTooLarge && (!o.Failed || o.Job.File != nil || q.Op == "cancel" || q.Mode == "background") {
		return false
	}
	if q.Op == "wait" || q.Op == "cancel" {
		return rec.Revision >= 5 && rec.Outcome != nil && rec.Outcome.Job.ID == q.ID
	}
	return rec.Outcome == nil || (q.Op == "act" || q.Op == "compute") && q.Task != "" && q.Task == rec.Outcome.Job.Task
}

// Replaying historical observations never creates a station. At the end of
// a snapshot, any uncollected job has lost its original file area. Close
// those requests once, including inactive allocations, in stable order.
func (z *zoneSession) lostJobs() (row, error) {
	selected := z.zoneRoute
	defer func() { z.zoneRoute = selected }()
	var ids []string
	for _, key := range slices.Sorted(maps.Keys(z.routes)) {
		z.zoneRoute = z.routes[key]
		for _, id := range slices.Sorted(maps.Keys(z.turns)) {
			t := z.turns[id]
			if t.job == nil {
				continue
			}
			if err := z.lostStationJob(t); err != nil {
				return nil, errRestore
			}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return row{"action": "lost-jobs", "requests": ids}, nil
}

func (z *zoneSession) replayLostJobs(q zoneInput) (row, error) {
	if !z.replaying || z.legacyWorkflow || !reflect.DeepEqual(q, zoneInput{Op: "lost-jobs"}) {
		return nil, errRestore
	}
	result, e := z.lostJobs()
	if result == nil {
		return nil, errRestore
	}
	return result, e
}
func (z *zoneSession) resolveStationSnapshot() error {
	out, err := z.lostJobs()
	if err != nil || out == nil {
		return err
	}
	z.history.append(zoneRecord{Revision: zoneRevision, Dispatch: true, Request: zoneInput{Op: "lost-jobs"}, Result: rowHash(out)})
	if z.history.full {
		return errHistoryCapacity
	}
	z.jobsLost = true
	return nil
}

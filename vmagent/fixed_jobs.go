package vmagent

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

type taskRow struct {
	batch   *scriptBatch
	info    station.JobInfo
	request station.TaskRequest
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
}
type FixedJobs struct {
	mu                   sync.Mutex
	folder               *FolderService
	rows                 []*taskRow
	changes              chan struct{}
	workers              sync.WaitGroup
	limits               station.Settings // numeric ceilings only, never permissions
	reservedMB, running  int
	closed               bool
	denyTask, denyScript bool
}

func NewFixedJobs(folder *FolderService, limit int) *FixedJobs {
	if limit == 0 {
		limit = 4
	}
	limits := station.Settings{MaxJobs: limit}.Limits(0, 0)
	return &FixedJobs{folder: folder, limits: limits, changes: make(chan struct{}, 1)}
}
func (j *FixedJobs) Changes() <-chan struct{} { return j.changes }
func (j *FixedJobs) notify() {
	select {
	case j.changes <- struct{}{}:
	default:
	}
}
func (j *FixedJobs) Close() {
	j.mu.Lock()
	j.closed = true
	for _, v := range j.rows {
		j.cancelLocked(v)
	}
	j.mu.Unlock()
	j.workers.Wait()
}
func finished(state string) bool { return state == "done" || state == "cancelled" || state == "failed" }
func (j *FixedJobs) cancelLocked(v *taskRow) {
	switch v.info.State {
	case "queued":
		v.info.State = "cancelled"
		v.cancel()
		close(v.done)
	case "running":
		v.info.State = "cancelling"
		v.cancel()
	default:
		return
	}
	j.notify()
}

func (j *FixedJobs) List(active bool) []proto.ActiveJob {
	rows := []proto.ActiveJob{}
	j.visitVisible(active, func(row station.JobSummary) { rows = append(rows, row.ActiveJob) })
	return rows
}

// Summaries preserves the original jobs display fields, newest first.
// Keep the same visibility checks as List and omit the entire TaskResult.
func (j *FixedJobs) Summaries() []station.JobSummary {
	rows := []station.JobSummary{}
	j.visitVisible(false, func(row station.JobSummary) { rows = append(rows, row) })
	return rows
}

func (j *FixedJobs) visitVisible(active bool, add func(station.JobSummary)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := len(j.rows) - 1; i >= 0; i-- {
		if !j.allowedLocked(j.rows[i].batch != nil) {
			continue
		}
		a := j.rows[i].info
		if active && a.State != "running" && a.State != "cancelling" {
			continue
		}
		add(station.JobSummary{
			ActiveJob: proto.ActiveJob{ID: a.ID, Task: a.Task, State: a.State},
			Step:      a.Step,
			Message:   a.Message,
		})
	}
}

func (j *FixedJobs) scheduleLocked() {
	if j.closed {
		return
	}
	// The configured limit is still reported while guest memory leaves no
	// slot. Queued rows retain their IDs and their original batch order.
	limit := j.limits.TaskBudget(0, 0, j.reservedMB, 0).Jobs
	for _, r := range j.rows {
		if j.running >= limit {
			return
		}
		if r.info.State != "queued" {
			continue
		}
		if r.batch != nil {
			if r.batch.running >= r.batch.max {
				continue
			}
			r.batch.running++
		}
		j.running++
		r.info.State = "running"
		j.workers.Add(1)
		go j.work(r)
	}
}
func (j *FixedJobs) submit(q station.TaskRequest) (*taskRow, error) {
	if err := q.Validate(); err != nil {
		return nil, fileFailure("badrequest", err.Error())
	}
	// Only direct requests already carry logical names. A private staging
	// mapper runs in the worker before any result file is opened.
	if q.Task == "ZIP打包" && j.folder.ArchivePath == nil && ValidateZIPMembers(q.Args) != nil {
		return nil, fileFailure("badrequest", "固定任务参数不对")
	}
	rows, e := j.enqueue([]station.TaskRequest{q}, nil)
	if e != nil {
		return nil, e
	}
	return rows[0], nil
}
func (j *FixedJobs) action(id string, cancel bool) (station.JobInfo, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, r := range j.rows {
		if r.info.ID == id && j.allowedLocked(r.batch != nil) {
			if cancel {
				j.cancelLocked(r)
			}
			return r.info, nil
		}
	}
	return station.JobInfo{}, fileFailure("notfound", "找不到这个任务")
}
func (j *FixedJobs) Handle(ctx context.Context, m proto.Msg) (proto.Msg, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Job requests share the station session with ID-zero policy and telemetry
	// frames. Keep a zero ID out of the task queue so a reply cannot be mistaken
	// for one of those control frames.
	if m.ID == 0 {
		return folderReply(m.ID, nil, errFolderRequest)
	}
	if m.T == "script" {
		return j.scriptRequest(m)
	}
	if m.T == "run" {
		var q station.TaskRequest
		if station.DecodeStrict(m.Body, &q) != nil {
			return folderReply(m.ID, nil, errFolderRequest)
		}
		v, e := j.submit(q)
		if e != nil {
			return folderReply(m.ID, nil, e)
		}
		// Short local operations can complete within one request. Long work always
		// returns a job number and is independent of the client's connection.
		select {
		case <-v.done:
		case <-time.After(20 * time.Millisecond):
		case <-ctx.Done():
		}
		j.mu.Lock()
		info := v.info
		j.mu.Unlock()
		return folderReply(m.ID, info, nil)
	}
	var a station.TaskAction
	if m.T != "wait" && m.T != "cancel" || station.DecodeStrict(m.Body, &a) != nil || a.ID == "" || len(a.ID) > 64 {
		return folderReply(m.ID, nil, errFolderRequest)
	}
	info, e := j.action(a.ID, m.T == "cancel")
	return folderReply(m.ID, info, e)
}
func taskError(err error) string {
	var e *vmproto.Error
	switch {
	case errors.As(err, &e):
		return e.Msg
	case errors.Is(err, os.ErrNotExist):
		return "找不到输入文件"
	default:
		return "处理失败，请核对输入文件和可用空间"
	}
}
func (j *FixedJobs) work(r *taskRow) {
	defer j.workers.Done()
	f := j.folder
	var out station.TaskResult
	var err error
	// Results stay private until the last cancellation check. Never hold the
	// queue lock while waiting for the file lane or doing expensive decoding.
	select {
	case f.lane <- struct{}{}:
		defer func() { <-f.lane }()
		f.expire()
		if r.ctx.Err() == nil {
			j.mu.Lock()
			r.info.Step = "处理中"
			j.mu.Unlock()
			out, err = f.perform(r.ctx, r.info.ID, r.request)
		}
	case <-r.ctx.Done():
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	cancelled := r.ctx.Err() != nil
	if outFinish := out.Finish(err == nil && !cancelled); err == nil {
		err = outFinish
	}
	r.info.Step = ""
	switch {
	case cancelled:
		r.info.State = "cancelled"
	case err != nil:
		r.info.State = "failed"
		r.info.Message = taskError(err)
	default:
		r.info.State = "done"
		r.info.TaskResult = out
		switch r.request.Task {
		case "自检":
			r.info.Message = "离线任务目录读写校验通过"
		case "文件校验", "ZIP打包", "ZIP解包", "表格概览", "表格统计", "表格查询", "表格转Excel":
			// These file and table handlers return no overriding result note.
			// Save the default only when this worker publishes a new result.
			r.info.Message = r.request.Task + "完成"
		}
	}
	r.cancel()
	close(r.done)
	j.running--
	if r.batch != nil {
		r.batch.running--
	}
	j.scheduleLocked()
	j.notify()
}

// CancelTier serializes policy removal with scheduling and publication.
func (j *FixedJobs) CancelTier(tier string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, r := range j.rows {
		isScript := r.request.Task == "受控程序"
		if (tier == "script" && isScript) || (tier == "task" && !isScript) {
			j.cancelLocked(r)
		}
	}
}

func (j *FixedJobs) allowedLocked(script bool) bool {
	if script {
		return !j.denyScript
	}
	return !j.denyTask
}

// SetPermissions is the disposable station's policy boundary. Resolve
// wait/cancel permissions from the admitted row, never from caller input.
// A subsequent grant can reveal the cancelled history but cannot restart it.
func (j *FixedJobs) SetPermissions(task, script bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.setPermissionsLocked(task, script)
}

// RestrictPermissions applies withdrawals from a policy whose region was
// rejected. It cannot turn an invalid region into a new permission.
func (j *FixedJobs) RestrictPermissions(task, script bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.setPermissionsLocked(task && !j.denyTask, script && !j.denyScript)
}

// SetLocalPolicy serializes a synthetic owner's job ceiling and permissions
// with queue admission and result publication. A lower limit drains existing
// work; a withdrawn permission also cancels already admitted work.
func (j *FixedJobs) SetLocalPolicy(limit int, task, script bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	cfg := j.limits
	cfg.MaxJobs = min(max(limit, 1), 16)
	j.applyLimitsLocked(cfg, task, script)
}

func (j *FixedJobs) setPermissionsLocked(task, script bool) {
	if j.denyTask == !task && j.denyScript == !script {
		return
	}
	j.denyTask, j.denyScript = !task, !script
	for _, r := range j.rows {
		if !j.allowedLocked(r.batch != nil) {
			j.cancelLocked(r)
		}
	}
	j.notify()
}

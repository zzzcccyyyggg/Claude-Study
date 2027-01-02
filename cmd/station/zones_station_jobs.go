package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"wscompute/gate"
	"wscompute/proto"
	"wscompute/station"
)

// The slot event loop is serialized. Retain only the facts necessary to
// validate a later observation, never the staging buffers or the output.
type slotJobCheck struct {
	readyImage                   *station.OutputFile
	imageBatch                   bool
	task, name, digest, expected string
	size                         int64
}

// The workspace can defer collection for an explicit wait. This flag stays
// on the private relay and never changes the station's wire protocol.
type deferFixedGet struct{}

var slotJobID = regexp.MustCompile("^[A-Za-z0-9_-]{1,64}$")
var errSlotJob = errors.New("任务编号、名称或状态不符")

func slotJobPending(state string) bool {
	return state == "queued" || state == "running" || state == "cancelling"
}

func validSlotJob(id, task, state string) bool {
	return slotJobID.MatchString(id) && !strings.HasPrefix(id, "vm-") && task != "" && (slotJobPending(state) || state == "done" || state == "failed" || state == "cancelled")
}

func (s *localSlot) forget(id string) {
	if s.proxy != nil {
		_, _ = s.remote(stationCall{Op: "forget", ID: id}, nil)
		return
	}
	s.clearReceiver(id)
	delete(s.checks, id)
}

// launch makes no follow-up wait/get request, even if the initial reply
// already reports a terminal state. The caller explicitly collects via wait.
func (s *localSlot) launch(ctx context.Context, kind string, files []labFile, params ...string) (labTask, error) {
	return s.executeFixed(ctx, true, nil, kind, files, params...)
}

// Only an explicit workspace step selects a fixed task. No paths or
// executable instructions are taken from chat text.
func (s *localSlot) submitFixed(ctx context.Context, job *station.JobInfo, attempt *uploadAttempt, kind string, files []labFile, params ...string) (t labTask, e error) {
	t.Task = kind
	if attempt == nil {
		attempt = &uploadAttempt{batch: s.seq + 1}
	}
	var q station.TaskRequest
	var paths []string
	var staged *pcStage
	if len(attempt.sources) > 0 {
		if len(files) != 0 || attempt.resuming || attempt.interrupt || attempt.first != 0 {
			return t, errSlotJob
		}
		staged = s.pcStageFor(attempt.request)
		q, paths, e = staged.task(kind, attempt.sources, params)
	} else {
		q, paths, files, e = zoneTask(kind, batchDir(attempt.batch), files, params)
	}
	if e != nil {
		return t, e
	}
	request := func(op string, body, reply any) error {
		if attempt.imageBatch {
			return s.nativeRequest(ctx, &t, op, body, reply)
		}
		return s.call(&t, op, body, reply)
	}
	for i, f := range files {
		if i < attempt.first {
			continue
		}
		if e = ctx.Err(); e != nil {
			return t, e
		}
		if len(f.Data) > station.InlineBytes {
			s.seq++
			trace, progress, err := s.gateway.PutLocalBlocksProgress(ctx, s.seq, paths[i], f.Data, attempt.interrupt)
			if receipt := attempt.observe(i, progress, err); receipt != nil {
				t.Upload = receipt
			}
			t.Trace = append(t.Trace, trace...)
			if err != nil {
				return t, err
			}
			continue
		}
		var put proto.PutReply
		if e = request("put", proto.PutReq{Path: paths[i], Size: int64(len(f.Data)), Sha256: digestFile(f.Data), Data: f.Data}, &put); e != nil {
			return t, e
		}
		if !put.Done {
			return t, errors.New("附件没有完整写入")
		}
	}
	if e = ctx.Err(); e != nil {
		return t, e
	}
	if attempt.begin != nil && !attempt.begin() {
		return t, errNoTurn
	}
	if e = request("run", q, job); e != nil {
		return t, e
	}

	if !validSlotJob(job.ID, job.Task, job.State) || job.Task != kind {
		return t, errSlotJob
	}
	if s.checks == nil {
		s.checks = make(map[string]slotJobCheck)
	}
	if _, exists := s.checks[job.ID]; exists {
		return t, errSlotJob
	}
	ref := slotJobCheck{task: kind, imageBatch: attempt.imageBatch}
	if kind == "文件校验" {
		if staged != nil {
			_, info, _ := staged.source(attempt.sources[0])
			ref.name, ref.size, ref.digest = path.Base(attempt.sources[0]), info.size, info.digest
		} else {
			ref.name = files[0].Name
			ref.size = int64(len(files[0].Data))
			ref.digest = digestFile(files[0].Data)
		}
		if len(params) == 1 {
			ref.expected = strings.ToLower(params[0])
		}
	}
	// Validate even an immediately completed background reply before it
	// creates a job binding. A batch stores only its per-image descriptor.
	receipt := taskObservation(*job, ref)
	if _, ok := receipt.stdout(labTask{ID: job.ID, Task: job.Task, State: job.State}); !ok {
		return t, errSlotJob
	}
	if !attempt.imageBatch {
		t.Receipt = receipt
	} else if job.State == "done" {
		ref.readyImage = job.Output
		t.ReadyImage = job.Output
	}
	s.checks[job.ID] = ref
	if staged != nil {
		// Multiple independent image jobs use the same validated stage.
		// The owning turn is consumed as a whole by pcImageRun.
		if !attempt.imageBatch {
			staged.job = job.ID
		}
		paths = nil
	}
	s.recordFolder(job.ID, attempt, paths)
	t.ID, t.State = job.ID, job.State
	return t, nil
}

// Only fixed task submissions create checks. A busy check can still obtain
// a filtered jobs reply while the station owner or workspace has withdrawn
// that tier. Such a reply says nothing about eviction of those submissions.
func (s *localSlot) taskHistoryVisible() bool {
	st := s.gateway.LocalStatus()
	return st.Online && !st.Paused && slices.Contains(st.Effective, "task")
}

// list includes finished history in the same newest-first order as the
// station. A lost local check is never recreated from a list observation.
func (s *localSlot) list(ctx context.Context) ([]station.JobSummary, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if s.proxy != nil {
		v, e := s.remote(stationCall{Op: "list"}, nil)
		return v.Jobs, e
	}
	canPrune := len(s.checks) > 0 && s.taskHistoryVisible()
	var reply station.JobsReply
	if e := s.call(&labTask{}, "jobs", struct{}{}, &reply); e != nil {
		return nil, e
	}
	if reply.Jobs == nil || len(reply.Jobs) > station.FixedHistory {
		return nil, errSlotJob
	}
	seen := map[string]bool{}
	for _, job := range reply.Jobs {
		ref, known := s.checks[job.ID]
		if seen[job.ID] || !validSlotJob(job.ID, job.Task, job.State) || known && job.Task != ref.task {
			return nil, errSlotJob
		}
		seen[job.ID] = true
	}
	if canPrune && s.taskHistoryVisible() {
		for id := range s.checks {
			if !seen[id] {
				s.forget(id)
			}
		}
	}
	return reply.Jobs, nil
}

func (s *localSlot) wait(ctx context.Context, id string) (labTask, error) {
	return s.jobAction(ctx, "wait", id)
}

func (s *localSlot) cancel(ctx context.Context, id string) (labTask, error) {
	return s.jobAction(ctx, "cancel", id)
}

func (s *localSlot) jobAction(ctx context.Context, action, id string) (labTask, error) {
	deferred := ctx.Value(deferFixedGet{}) == true
	if deferred && (action != "wait" || ctx.Value(receiveInterrupt{}) == true) {
		return labTask{}, errSlotJob
	}
	if s.proxy != nil {
		return s.remoteAction(ctx, action, id)
	}
	ref, ok := s.checks[id]
	if !ok || deferred && ref.imageBatch || !slotJobID.MatchString(id) || strings.HasPrefix(id, "vm-") || action != "wait" && action != "cancel" && action != "collect-image" {
		return labTask{}, errSlotJob
	}
	t := labTask{ID: id, Task: ref.task}
	if e := ctx.Err(); e != nil {
		return t, e
	}
	var job station.JobInfo
	if action == "collect-image" {
		if !isPCImageTask(ref.task) || ref.readyImage == nil {
			return t, errSlotJob
		}
		t.State = "done"
		job.ID, job.Task, job.State, job.Output = t.ID, t.Task, t.State, ref.readyImage
		return s.collectFixed(ctx, t, job, ref)
	}
	var err error
	if isPCImageTask(ref.task) && action == "wait" {
		// A rate refusal does not reach the worker. Count only the accepted
		// wait, which has one matching progress observation.
		err = s.nativeRequest(ctx, &labTask{}, action, station.TaskAction{ID: id}, &job)
		if err == nil {
			t.Trace = append(t.Trace, action)
		} else if err == errPCRate {
			return t, gate.ErrLocalBusy
		}
	} else {
		err = s.call(&t, action, station.TaskAction{ID: id}, &job)
	}
	if e := err; e != nil {
		return t, e
	}
	if !validSlotJob(job.ID, job.Task, job.State) || job.ID != id || job.Task != ref.task {
		return t, errSlotJob
	}
	t.State = job.State
	if action == "cancel" {
		// The station returns a snapshot, including a result when the job
		// won the race. Never collect, grant directory access or forget it.
		t.Cancel = taskObservation(job, ref)
		if !t.cancelOutput(nil) {
			return labTask{}, errSlotJob
		}
		return t, nil
	}
	if action == "wait" && !ref.imageBatch && (!deferred || job.State != "done") {
		t.Receipt = taskObservation(job, ref)
		if t.Receipt == nil {
			return t, errSlotJob
		}
	}
	if action == "wait" && t.State == "done" {
		return s.collectFixed(ctx, t, job, ref)
	}
	return t, nil
}

// run preserves synchronous traces. A complete run result is collected
// directly, without fabricating an extra wait request for short jobs.
func (s *localSlot) run(ctx context.Context, kind string, files []labFile, params ...string) (labTask, error) {
	return s.executeFixed(ctx, false, nil, kind, files, params...)
}

func (s *localSlot) executeFixed(ctx context.Context, background bool, attempt *uploadAttempt, kind string, files []labFile, params ...string) (labTask, error) {
	if s.proxy != nil {
		return s.remoteRun(ctx, background, attempt, kind, files, params)
	}
	var job station.JobInfo
	t, e := s.submitFixed(ctx, &job, attempt, kind, files, params...)
	if background {
		return t, e
	}
	if e != nil {
		return t, e
	}
	defer s.forget(t.ID)
	if t.State == "done" {
		return s.collectFixed(ctx, t, job, s.checks[t.ID])
	}
	for slotJobPending(t.State) {
		select {
		case <-ctx.Done():
			canceled, _ := s.cancel(context.WithoutCancel(ctx), t.ID)
			t.Trace = append(t.Trace, canceled.Trace...)
			return t, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
		next, err := s.wait(ctx, t.ID)
		if next.Receipt != nil && t.Receipt != nil {
			next.Receipt.Progress = mergeProgress(t.Receipt.Progress, next.Receipt.Progress)
		}
		next.Trace = append(t.Trace, next.Trace...)
		next.Upload = t.Upload
		if err != nil {
			if ctx.Err() != nil && next.State == "" {
				canceled, _ := s.cancel(context.WithoutCancel(ctx), t.ID)
				next.Trace = append(next.Trace, canceled.Trace...)
			}
			return next, err
		}
		t = next
	}
	// A reported terminal failure is still a valid observation. Transport
	// failures above cannot produce a trusted terminal receipt.
	if t.State != "done" && !t.taskFailure() {
		return t, errors.New("算力任务没有正常完成")
	}
	return t, nil
}

// A suffix alone is insufficient: two valid job ids can end in the same
// "-id". Check the entire fixed filename, including the worker's prefix.
func validFixedOutputPath(id, task, filename string) bool {
	return validSlotJob(id, task, "done") && station.ValidSharedName(path.Base(filename)) &&
		nativeOutputFormat(task).Matches(id, filename)
}

func validDeferredOutput(id, task string, file station.OutputFile) bool {
	return validFixedOutputPath(id, task, file.Path) && file.Bytes <= gate.LocalAttachmentLimit &&
		(file.Bytes > 0 || task == "视频抽帧" && file.Bytes == -1)
}

func (s *localSlot) collectFixed(ctx context.Context, t labTask, job station.JobInfo, ref slotJobCheck) (labTask, error) {
	if e := ctx.Err(); e != nil {
		return t, e
	}
	if t.ID != job.ID || t.Task != job.Task || ref.task != job.Task || job.State != "done" || t.State != job.State {
		return t, errSlotJob
	}
	kind := ref.task
	deferred := ctx.Value(deferFixedGet{}) == true
	if deferred && (ref.imageBatch || job.Checksum != nil || job.Unpacked != nil || job.Output == nil && job.Frame == nil) {
		return t, errSlotJob
	}
	if kind == "文件校验" && job.Checksum == nil {
		return t, errors.New("算力任务缺少校验结果")
	}
	// Check the complete result before granting a directory, reserving a
	// transfer or sending get. A valid suffix is not a job identity.
	r := taskObservation(job, ref)
	if _, ok := r.stdout(t); !ok {
		return t, errSlotJob
	}
	switch {
	case job.Checksum != nil:
		t.Text = fmt.Sprintf("%s 共 %d 字节，SHA-256 为 %s", ref.name, job.Checksum.Bytes, job.Checksum.SHA256)
	case job.Output != nil || job.Frame != nil:
		knownSize := job.Output != nil
		if !knownSize {
			job.Output = &station.OutputFile{Path: job.Frame.Path}
		}
		name := path.Base(job.Output.Path)
		if job.Output.Bytes > gate.LocalAttachmentLimit {
			// A completed table can outgrow this bridge's download lane.
			// Preserve the terminal observation, never a get or folder grant.
			if !limitedTableSize(kind, job.Output.Bytes) || job.Frame != nil || ref.imageBatch {
				return t, errors.New("成果超出演示下载范围")
			}
			t.Receipt = r
			t.Receipt.TransferLimited = true
			t.Receipt.limitPreview()
			t.Text = fmt.Sprintf(limitedTableFormat(kind), job.Output.Bytes)
			if !t.taskOutput(nil, false) {
				return labTask{}, errSlotJob
			}
			return t, nil
		}
		if deferred {
			file := *job.Output
			if !knownSize {
				file.Bytes = -1
			}
			if !validDeferredOutput(job.ID, kind, file) {
				return t, errSlotJob
			}
			t.Deferred = &file
			t.WaitInfo = &fixedWait{Frame: r.Frame, Query: r.Query, Counts: r.Counts, Loudness: r.Loudness, Progress: r.Progress}
			if !t.WaitInfo.valid(t) {
				return labTask{}, errSlotJob
			}
			if f := s.folderResult(job.ID, file.Path, false); f != nil {
				f.fixedTask, f.deferred = kind, file
			}
			t.Text = file.Path
			return t, nil
		}
		data, err := s.fetchOutput(ctx, &t, *job.Output, knownSize)
		if err != nil {
			return t, err
		}
		t.File = &labFile{Name: name, Data: data}
		s.folderResult(job.ID, job.Output.Path, false)
		t.Text = fmt.Sprintf("%s已完成，生成 %d 字节的文件。", kind, len(data))
	case job.CSV != nil:
		t.Text = fmt.Sprintf("表格共 %d 行，%d 列。", job.CSV.Rows, len(job.CSV.Columns))
	case job.Stats != nil:
		t.Text = fmt.Sprintf("统计完成，共 %d 行，%d 列。", job.Stats.Rows, len(job.Stats.Columns))
	case job.Unpacked != nil:
		s.folderResult(job.ID, job.Unpacked.Path, true)
		t.Text = fmt.Sprintf("解包完成，共 %d 个文件，%d 字节。", job.Unpacked.Files, job.Unpacked.Bytes)
	case job.Video != nil:
		t.Text = fmt.Sprintf("视频 %d × %d，时长 %d 毫秒。", job.Video.Width, job.Video.Height, job.Video.DurationMS)
	case kind == "工具自检":
		t.Text = "工具自检已完成。"
	case kind == "自检":
		t.Text = "算力站自检已完成。"
	default:
		return t, errors.New("算力任务缺少结果")
	}
	return t, nil
}

var errDownloadChecksum = errors.New("成果内容不完整")

// Only an explicit output size authorizes a block transfer. A frame-only
// receipt still uses a bounded inline request.
func (s *localSlot) fetchOutput(ctx context.Context, t *labTask, file station.OutputFile, known bool) ([]byte, error) {
	if file.Bytes > station.InlineBytes {
		if !known {
			return nil, errSlotJob
		}
		if budget, ok := ctx.Value(stationResultBudget{}).(int64); ok && file.Bytes > budget {
			t.ResultTooLarge = true
			return nil, errHistoryCapacity
		}
		s.seq++
		var data []byte
		var trace []string
		var err error
		if s.worker != nil || ctx.Value(receiveInterrupt{}) == true || s.receivers[t.ID].dir != "" {
			data, trace, err = s.receiveOutput(ctx, t, file)
		} else {
			data, trace, err = s.gateway.GetLocalBlocks(ctx, s.seq, file.Path, file.Bytes)
		}
		t.Trace = append(t.Trace, trace...)
		return data, err
	}
	var get proto.GetReply
	req := proto.GetReq{Path: file.Path, Max: station.InlineBytes}
	if t.Task == "ZIP解包" || isPCImageTask(t.Task) {
		// Record one accepted get. Native retries only repeat requests
		// refused by the gateway before reaching the station.
		if err := s.nativeRequest(ctx, &labTask{}, "get", req, &get); err != nil {
			if err == errPCRate {
				return nil, gate.ErrLocalBusy
			}
			return nil, err
		}
		t.Trace = append(t.Trace, "get")
	} else if err := s.call(t, "get", req, &get); err != nil {
		return nil, err
	}
	// A VM copy or an archive member can legitimately have an explicit
	// zero length. The only unknown-size fixed output is a nonempty frame.
	if get.Xfer != "" || !known && get.Size <= 0 || get.Size > station.InlineBytes ||
		known && get.Size != file.Bytes || get.Size != int64(len(get.Data)) {
		return nil, errors.New("成果内容不完整")
	}
	if get.Sha256 != digestFile(get.Data) {
		return nil, errDownloadChecksum
	}
	return get.Data, nil
}

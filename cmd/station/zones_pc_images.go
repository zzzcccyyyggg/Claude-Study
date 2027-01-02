package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"reflect"
	"slices"
	"strings"
	"time"

	"wscompute/gate"
	"wscompute/proto"
)

// 图片批量 is a client loop. One position means one station receipt, even
// when several positions read the same source. Only the owning turn can wait.
type pcImageBatch struct {
	sources []string
	jobs    []labTask
	pending map[string]bool
}

func isPCImageTask(task string) bool {
	switch task {
	case "图片转格式", "图片改尺寸", "图片裁剪":
		return true
	}
	return false
}

func (t *zoneTurn) ownsStationJob(id string) bool {
	if id == "" {
		return false
	}
	if t.scripts != nil {
		return t.scripts.parent == id || t.scripts.find(id) != nil
	}
	if t.images == nil {
		return t.stationJobID == id
	}
	return slices.ContainsFunc(t.images.jobs, func(j labTask) bool { return j.ID == id })
}

func (b *pcImageBatch) outstanding() []string {
	var ids []string
	for _, j := range b.jobs {
		if b.pending[j.ID] {
			ids = append(ids, j.ID)
		}
	}
	return ids
}

func (b *pcImageBatch) next(t *zoneTurn) {
	for _, j := range b.jobs {
		if b.pending[j.ID] {
			t.stationJobID = j.ID
			t.job = &pendingStationJob{task: j.Task, state: j.State, viaBackend: true}
			return
		}
	}
	t.job = nil
}

func (b *pcImageBatch) cancelled(t *zoneTurn, j labTask) {
	for i, v := range b.jobs {
		if v.ID == j.ID {
			b.jobs[i].State = j.State
			break
		}
	}
	b.next(t)
}

func validImageReceipt(j labTask) bool {
	if j.State != "done" {
		return j.ReadyImage == nil
	}
	if j.ReadyImage == nil || j.ReadyImage.Bytes <= 0 {
		return false
	}
	ext := path.Ext(j.ReadyImage.Path)
	return (ext == ".jpg" || ext == ".png") && j.ReadyImage.Path == "成果/image-"+j.ID+ext
}

func validPCImageFile(j labTask) bool {
	if j.File == nil || len(j.File.Data) == 0 || len(j.File.Data) > gate.LocalAttachmentLimit || j.State != "done" || j.ResultTooLarge {
		return false
	}
	ext := path.Ext(j.File.Name)
	return (ext == ".png" || ext == ".jpg") && j.File.Name == "image-"+j.ID+ext &&
		j.Text == fmt.Sprintf("%s已完成，生成 %d 字节的文件。", j.Task, len(j.File.Data)) && !sensitiveJob(j)
}

func validPCImages(q zoneInput, o *recordedJob) bool {
	_, paths, e := splitPCImageArgs(q.Task, q.Params)
	if e != nil || !validBackground(q) || q.Op != "pc-image-batch" || q.Mode == "interrupt-upload" || o == nil || o.Failed ||
		len(o.Members) != len(paths) || len(o.ImageStates) != len(paths) || o.Job.Region == nil || o.Job.Status == nil ||
		!reflect.DeepEqual(o.Job, labTask{Region: o.Job.Region, Status: o.Job.Status}) {
		return false
	}
	seen := map[string]bool{}
	stopped := false
	for i, j := range o.Members {
		initial := o.ImageStates[i]
		if j.ID == "" {
			if initial != "" || !reflect.DeepEqual(j, labTask{Task: q.Task, State: j.State}) {
				return false
			}
			if stopped {
				if j.State != "skipped" {
					return false
				}
				continue
			}
			switch j.State {
			case "refused", "offline":
				stopped = true
			case "badimage", "notfound", "badpath":
			default:
				return false
			}
			continue
		}
		if stopped || seen[j.ID] || j.Task != q.Task || !validSlotJob(j.ID, j.Task, initial) || !validSlotJob(j.ID, j.Task, j.State) ||
			j.Status != nil || j.Region != nil || j.Upload != nil || !slices.Contains(j.Trace, "run") {
			return false
		}
		seen[j.ID] = true
		if q.Mode == "background" {
			if !validImageReceipt(j) || initial != j.State || j.File != nil || j.Text != "" || j.ResultTooLarge || j.Trace[len(j.Trace)-1] != "run" {
				return false
			}
		} else if j.ReadyImage != nil {
			return false
		} else if j.State == "done" {
			if !validPCImageFile(j) || !slices.Contains(j.Trace, "get") {
				return false
			}
		} else if slotJobPending(j.State) || j.File != nil || j.Text != "" {
			return false
		}
	}
	return true
}

// Once a turn has a private station directory, a removed or renamed file
// cannot fall back to a chat input with the same basename.
func (s *localSlot) imageSources(id string, q zoneInput, paths, options []string, inputs []labFile) error {
	staged := s.pcStageFor(id) != nil
	if s != nil && s.proxy != nil {
		v, e := s.remote(stationCall{Op: "pc-image-stage", ID: id}, nil)
		if e != nil {
			return e
		}
		staged = v.Bound != 0
	}
	for i, src := range paths {
		if staged && !strings.HasPrefix(src, nativeInput) {
			n, e := s.pcPlan(id, q.Task, append([]string{src}, options...))
			if e != nil || n != 1 {
				return errNoTurn
			}
			inputs[i] = labFile{}
		} else if inputs[i].Name == "" {
			return errNoTurn
		}
	}
	return nil
}

func (z *zoneSession) pcImageRun(ctx context.Context, q zoneInput) (row, error) {
	t, n, err := z.pcFolderOwner(q)
	if err != nil || !t.canCompute || t.job != nil || t.stationJobID != "" || t.stationAnswer != "" || t.member != "" || t.output != nil ||
		t.decision != nil || t.images != nil || !validBackground(q) || q.Mode == "interrupt-upload" || len(t.inputs) == 0 {
		return nil, errNoTurn
	}
	if p, ok := z.queue.Progress(t.id); !ok || p.Phase != "sent" {
		return nil, errNoTurn
	}
	inputs, err := pcImageInputs(q.Task, q.Params, t.inputs)
	if err != nil {
		return nil, err
	}
	options, paths, _ := splitPCImageArgs(q.Task, q.Params)
	view, e := z.manager.LocaleStatus(t.work)
	if e != nil {
		return nil, e
	}
	region := proto.WorkspaceRegion{Timezone: view.Identity.Timezone, Locale: view.Identity.Locale}
	var o *recordedJob
	if z.replaying {
		o, z.outcome = z.outcome, nil
	} else {
		run, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		// An unbound path must not create or reconfigure a worker.
		prior := z.slots[n]
		if prior != nil && prior.disconnected() {
			prior = nil
		}
		if e = prior.imageSources(t.id, q, paths, options, inputs); e != nil || run.Err() != nil {
			return nil, errNoTurn
		}
		s, e := z.prepareStation(run, n, region)
		if e != nil {
			return nil, e
		}
		if q.Mode != "background" && s.guestHoldsQueue() {
			return nil, errQueueHeld
		}
		if z.store != nil {
			z.fenced = true
			if e = z.save(z.store, q.ID); e != nil {
				return nil, e
			}
		}
		o = s.runPCImages(run, q, options, paths, inputs)
		status := s.lastStatus()
		o.Job = labTask{Status: &status, Region: &region}
	}
	if !validPCImages(q, o) || *o.Job.Region != region {
		return nil, errRestore
	}
	for _, j := range o.Members {
		if j.ID == "" {
			continue
		}
		for _, other := range z.turns {
			if other.ownsStationJob(j.ID) {
				return nil, errRestore
			}
		}
	}
	if !z.replaying && z.history != nil {
		z.outcome = o
	}
	z.captureStation(t.work, n, o.Job.Status)
	b := &pcImageBatch{sources: paths, jobs: slices.Clone(o.Members), pending: map[string]bool{}}
	t.images = b
	t.canCompute = false
	rows := make([]row, len(paths))
	var start, end []string
	code := 0
	for i, j := range b.jobs {
		rows[i] = pcImageRow(paths[i], j)
		if j.State == "offline" {
			code = 3
		} else if code == 0 && (j.ID == "" || j.State == "failed" || j.State == "cancelled") {
			code = 1
		}
		if j.ID == "" {
			continue
		}
		z.remember(t, n, j)
		if q.Mode == "background" {
			b.pending[j.ID] = true
		}
		start = append(start, pcImageLine(paths[i], o.ImageStates[i], j))
		if o.ImageStates[i] != j.State {
			end = append(end, pcImageLine(paths[i], j.State, j))
		}
	}
	out := pcReply("submitted", t.work, n, code, strings.Join(append(start, end...), "\n"))
	out["id"], out["task"], out["jobs"], out["remaining"] = t.id, q.Task, rows, len(b.pending)
	if len(b.pending) > 0 {
		b.next(t)
		return out, nil
	}
	out["action"] = "completed"
	if code != 0 {
		out["action"] = "failed"
	}
	return z.finishPCImages(ctx, t, out)
}

func pcImageLine(src, state string, j labTask) string {
	labels := map[string]string{"queued": "排队中", "running": "运行中", "cancelling": "正在取消", "done": "已完成", "cancelled": "已取消", "failed": "失败"}
	text := fmt.Sprintf("「%s」 → %s  %s  %s", pcVisible(src), j.ID, j.Task, labels[state])
	if state == "done" && j.ReadyImage != nil {
		text += "\n图片：" + j.ReadyImage.Path + "\n大小：" + pcSize(float64(j.ReadyImage.Bytes))
	} else if state == "done" && j.File != nil {
		text += "\n图片：成果/" + j.File.Name + "\n大小：" + pcSize(float64(len(j.File.Data)))
	}
	return text
}

func pcImageRow(source string, j labTask) row {
	r := row{"source": source, "job": j.ID, "state": j.State, "requests": j.Trace}
	if f := j.File; f != nil {
		r["name"], r["size"], r["sha256"] = f.Name, len(f.Data), digestFile(f.Data)
	}
	if j.ResultTooLarge {
		r["reason"] = "result-capacity"
	}
	return r
}

func (z *zoneSession) pcImageWait(ctx context.Context, t *zoneTurn, j labTask, failed bool, out row) (row, error) {
	b := t.images
	index := slices.IndexFunc(b.jobs, func(item labTask) bool { return item.ID == j.ID })
	if index < 0 || !b.pending[j.ID] || j.State == "done" && (!validPCImageFile(j) || failed) {
		return nil, errRestore
	}
	if ready := b.jobs[index].ReadyImage; ready != nil && j.File != nil && (ready.Path != "成果/"+j.File.Name || ready.Bytes != int64(len(j.File.Data))) {
		return nil, errRestore
	}
	b.jobs[index] = j
	delete(b.pending, j.ID)
	b.next(t)
	for k, v := range pcImageRow(b.sources[index], j) {
		out[k] = v
	}
	out["action"], out["remaining"], out["exit_code"] = "completed", len(b.pending), 0
	if j.State != "done" || failed {
		out["action"], out["exit_code"] = "failed", 1
	}
	if j.State == "cancelled" {
		out["action"] = "cancelled"
	}
	if len(b.pending) > 0 {
		return out, nil
	}
	return z.finishPCImages(ctx, t, out)
}

func (z *zoneSession) finishPCImages(ctx context.Context, t *zoneTurn, out row) (row, error) {
	var files []*labFile
	b := t.images
	for i, j := range b.jobs {
		if j.File != nil {
			files = append(files, j.File)
		}
		b.jobs[i] = labTask{ID: j.ID, Task: j.Task, State: j.State}
	}
	text := fmt.Sprintf("%s共 %d 张，完成 %d 张，未完成 %d 张。", b.jobs[0].Task, len(b.jobs), len(files), len(b.jobs)-len(files))
	if len(files) > 0 && (!z.pcMemberSpace(t, files) || z.publishPCMembers(ctx, t, files) != nil) {
		text += "文件未能发布到当前会话。"
		out["action"], out["exit_code"], out["reason"] = "failed", 1, "publication"
	}
	return z.finishStationTurn(t, true, out, text)
}

// Drain after submitting every image, except when an explicit queue
// rejection lets the oldest receipt free a slot. Never retry an ambiguous run.
func drivePCImages(ctx context.Context, task string, n int, bg bool, submit func(int) (labTask, error), collect func(labTask) labTask) *recordedJob {
	o := &recordedJob{Members: make([]labTask, n), ImageStates: make([]string, n)}
	var pending []int
	waitFirst := func() {
		i := pending[0]
		pending = pending[1:]
		o.Members[i] = collect(o.Members[i])
	}
	stopped := false
	for i := 0; i < n; i++ {
		if stopped {
			o.Members[i] = labTask{Task: task, State: "skipped"}
			continue
		}
		for {
			j, e := submit(i)
			if e != nil {
				if errors.Is(e, gate.ErrLocalBusy) && !bg && len(pending) > 0 && ctx.Err() == nil {
					waitFirst()
					continue
				}
				state := "refused"
				if gate.IsLocalDisconnect(e) || ctx.Err() != nil {
					state = "offline"
				}
				for _, k := range []string{"badpath", "notfound", "badimage"} {
					if strings.HasPrefix(e.Error(), k+" ") {
						state = k
					}
				}
				stopped = state == "refused" || state == "offline"
				o.Members[i] = labTask{Task: task, State: state}
				break
			}
			o.Members[i], o.ImageStates[i] = j, j.State
			if !bg {
				if slotJobPending(j.State) {
					pending = append(pending, i)
				} else {
					o.Members[i] = collect(j)
				}
			}
			break
		}
	}
	for len(pending) > 0 {
		waitFirst()
	}
	return o
}

func (s *localSlot) runPCImages(ctx context.Context, q zoneInput, options, paths []string, inputs []labFile) *recordedJob {
	budget, bounded := ctx.Value(stationResultBudget{}).(int64)
	submit := func(i int) (labTask, error) {
		a := &uploadAttempt{batch: s.seq + 1, request: q.ID, imageBatch: true}
		var files []labFile
		if inputs[i].Name == "" {
			a.sources = []string{paths[i]}
		} else {
			files = inputs[i : i+1]
		}
		j, e := s.executeFixed(ctx, true, a, q.Task, files, options...)
		j.Upload = nil
		return j, e
	}
	collect := func(j labTask) labTask {
		defer s.forget(j.ID)
		run := ctx
		if bounded {
			run = context.WithValue(ctx, stationResultBudget{}, budget)
		}
		// A terminal run reply already provides the output. Fetch it
		// from the station receipt without fabricating a wait command.
		if j.State == "failed" || j.State == "cancelled" {
			return j
		}
		action := "wait"
		if j.State == "done" {
			action = "collect-image"
		}
		trace := j.Trace
		for {
			next, err := s.jobAction(run, action, j.ID)
			trace = append(trace, next.Trace...)
			if err != nil || ctx.Err() != nil {
				return labTask{Task: j.Task, ID: j.ID, Trace: trace, State: "failed", ResultTooLarge: next.ResultTooLarge}
			}
			if !slotJobPending(next.State) {
				next.Trace = trace
				if f := next.File; f != nil && bounded {
					cost := int64((len(f.Data) + 2) / 3 * 3)
					if cost > budget {
						return labTask{Task: j.Task, ID: j.ID, Trace: trace, State: "failed", ResultTooLarge: true}
					}
					budget -= cost
				}
				return next
			}
			select {
			case <-ctx.Done():
				return labTask{Task: j.Task, ID: j.ID, Trace: trace, State: "failed"}
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	return drivePCImages(ctx, q.Task, len(paths), q.Mode == "background", submit, collect)
}

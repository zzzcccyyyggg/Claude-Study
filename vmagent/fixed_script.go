package vmagent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

// All entries of a batch share a concurrency allowance and one admission.
// A task retains its own lifecycle, cancellation and result.
type scriptBatch struct{ max, running int }

func (j *FixedJobs) enqueue(requests []station.TaskRequest, batch *scriptBatch) ([]*taskRow, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil, context.Canceled
	}
	if !j.allowedLocked(batch != nil) {
		return nil, fileFailure("disabled", "当前策略不允许该操作")
	}
	// Check already validated table requests after the permission check and
	// before reserving history. A refusal must not evict an older receipt.
	if batch == nil {
		for _, q := range requests {
			if err := j.folder.checkTableInputs(q); err != nil {
				return nil, err
			}
		}
	}
	needed := len(j.rows) + len(requests) - station.FixedHistory
	if needed > 0 {
		available := 0
		for _, v := range j.rows {
			if finished(v.info.State) {
				available++
			}
		}
		if available < needed {
			return nil, fileFailure("busy", "任务队列已满")
		}
		j.rows = slices.DeleteFunc(j.rows, func(v *taskRow) bool {
			if needed > 0 && finished(v.info.State) {
				needed--
				return true
			}
			return false
		})
	}
	out := make([]*taskRow, 0, len(requests))
	for _, q := range requests {
		ctx, cancel := context.WithCancel(context.Background())
		q.Args = slices.Clone(q.Args)
		v := &taskRow{info: station.JobInfo{ID: strings.ToLower(rand.Text()[:26]), Task: q.Task, State: "queued"}, request: q, batch: batch, ctx: ctx, cancel: cancel, done: make(chan struct{})}
		j.rows = append(j.rows, v)
		out = append(out, v)
	}
	j.scheduleLocked()
	j.notify()
	return out, nil
}
func (j *FixedJobs) scriptRequest(m proto.Msg) (proto.Msg, error) {
	b, e := station.DecodeScripts(m.Body)
	if e != nil {
		return folderReply(m.ID, nil, fileFailure("badrequest", e.Error()))
	}
	tasks := make([]station.TaskRequest, len(b.Programs))
	for i, c := range b.Programs {
		tasks[i] = station.TaskRequest{Task: "受控程序", Args: append([]string{c.Program}, c.Args...)}
	}
	rows, err := j.enqueue(tasks, &scriptBatch{max: b.Parallel})
	if err != nil {
		return folderReply(m.ID, nil, err)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(rows) == 1 {
		return folderReply(m.ID, rows[0].info, nil)
	}
	infos := make([]station.JobInfo, len(rows))
	for i, v := range rows {
		infos[i] = v.info
	}
	return folderReply(m.ID, map[string]any{"jobs": infos}, nil)
}

// Never dispatch script bytes to a runtime. The offline verifier recognizes
// one literal print statement (JSON string syntax) in the generated fixtures.
// All other input, including WASM binaries, has an explicit unsupported result.
func (f *FolderService) literalOutput(ctx context.Context, q station.TaskRequest) (out station.TaskResult, err error) {
	started := time.Now()
	src := q.Args[0]
	in, st, err := f.input(src, 256<<10)
	if err != nil {
		return out, err
	}
	data, e := readContextLimited(ctx, in, st.Size())
	if check := checkedClose(in, st); check != nil {
		return out, check
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if e != nil || int64(len(data)) != st.Size() {
		return out, errFolderChanged
	}
	s := strings.TrimSpace(string(data))
	prefix := ""
	switch strings.ToLower(path.Ext(src)) {
	case ".js":
		prefix = "console.log("
		s = strings.TrimSuffix(s, ";")
	case ".py":
		prefix = "print("
	}
	v := &station.ScriptResult{}
	out.Script = v
	literal, ok := strings.CutPrefix(s, prefix)
	literal, closed := strings.CutSuffix(literal, ")")
	literal = strings.TrimSpace(literal)
	var text string
	if prefix == "" || !ok || !closed || !strings.HasPrefix(literal, "\"") || json.Unmarshal([]byte(literal), &text) != nil {
		v.Exit = 1
		v.Error = station.LiteralUnsupported
	} else {
		text += "\n"
		if len(text) > 64<<10 {
			text = strings.ToValidUTF8(text[:64<<10], "")
			v.Truncated = true
		}
		v.Stdout = text
	}
	v.Seconds = time.Since(started).Seconds()
	return out, nil
}

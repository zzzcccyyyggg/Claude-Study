package main

import (
	"fmt"
	"slices"
	"wscompute/gate"
	"wscompute/station"
)

// The transcript records observations, never a connection, a grant or a
// station path. Only the original live slot can still own the staged bytes.
type uploadReceipt struct {
	File         int   `json:"file"`
	SavedBlocks  int   `json:"saved_blocks"`
	SavedBytes   int64 `json:"saved_bytes"`
	ReusedBlocks int   `json:"reused_blocks"`
	Interrupted  bool  `json:"interrupted,omitempty"`
	Restarted    bool  `json:"restarted,omitempty"`
}

type pendingUpload struct {
	owner    *localSlot
	batch    uint64
	slot     int
	op, task string
	params   []string
	inputs   []uploadInput
	receipt  uploadReceipt
}

type uploadInput struct{ name, digest string }

func (p *pendingUpload) matches(q zoneInput, files []labFile) bool {
	if p.op != q.Op || p.task != q.Task || !slices.Equal(p.params, q.Params) || len(p.inputs) != len(files) {
		return false
	}
	for i, f := range files {
		if p.inputs[i].name != f.Name || p.inputs[i].digest != digestFile(f.Data) {
			return false
		}
	}
	return true
}

func (t *zoneTurn) keepUpload(q zoneInput, slot int, s *localSlot, attempt *uploadAttempt, r uploadReceipt) {
	p := &pendingUpload{slot: slot, op: q.Op, task: q.Task, params: slices.Clone(q.Params), receipt: r}
	if attempt != nil {
		p.owner = s
		p.batch = attempt.batch
	}
	for _, f := range t.inputs {
		p.inputs = append(p.inputs, uploadInput{f.Name, digestFile(f.Data)})
	}
	t.upload = p
}

// Keep the original directory across retry even if other jobs and polling
// requests advanced the message counter. Files before first were committed.
type uploadAttempt struct {
	request                        string
	sources                        []string
	imageBatch                     bool
	batch                          uint64
	first                          int
	interrupt, resuming, restarted bool
	begin                          func() bool
}

func (s *localSlot) uploadAttempt(t *zoneTurn, interrupt bool) *uploadAttempt {
	a := &uploadAttempt{batch: s.seq + 1, interrupt: interrupt}
	if p := t.upload; p != nil {
		a.resuming = true
		if p.owner == s {
			a.batch = p.batch
			a.first = p.receipt.File - 1
		} else {
			// A process restart loses the temporary station. A new explicit
			// submission must stage every input before it can issue run.
			a.restarted = true
		}
	}
	return a
}

func batchDir(batch uint64) string { return fmt.Sprintf("素材/批次-%d/", batch) }

func (a *uploadAttempt) observe(file int, progress gate.UploadProgress, err error) *uploadReceipt {
	stopped := err != nil && progress.Resumable
	if !stopped && !a.interrupt && (!a.resuming || (!a.restarted && file != a.first)) {
		return nil
	}
	return &uploadReceipt{File: file + 1, SavedBlocks: progress.SavedBlocks, SavedBytes: progress.SavedBytes,
		ReusedBlocks: progress.ReusedBlocks, Interrupted: stopped, Restarted: a.restarted}
}

func (r uploadReceipt) valid(files []labFile) bool {
	if r.File < 1 || r.File > len(files) {
		return false
	}
	n := int64(len(files[r.File-1].Data))
	blocks := station.FolderBlocks(n)
	if n <= station.InlineBytes || r.ReusedBlocks < 0 || r.SavedBlocks < r.ReusedBlocks || r.SavedBlocks > blocks {
		return false
	}
	// Only the final block may be shorter. A fresh put can advertise
	// non-contiguous ranges, including the last block without the first.
	full := int64(r.SavedBlocks) * station.ChunkSize
	if r.SavedBlocks == 0 {
		return r.SavedBytes == 0
	}
	return (r.SavedBlocks < blocks && r.SavedBytes == full) ||
		r.SavedBytes == full-station.ChunkSize+int64(station.FolderChunk(n, blocks-1))
}

func canInterruptUpload(q zoneInput, files []labFile) bool {
	if !slices.ContainsFunc(files, func(f labFile) bool { return len(f.Data) > station.InlineBytes }) {
		return false
	}
	_, _, _, err := zoneTask(q.Task, batchDir(1), files, q.Params)
	return err == nil
}

func preRunTrace(trace []string) bool {
	if len(trace) == 0 || trace[0] != "put" {
		return false
	}
	for _, op := range trace {
		switch op {
		case "put", "xfer.pc", "chunk", "commit":
		default:
			return false
		}
	}
	return trace[len(trace)-1] != "commit"
}

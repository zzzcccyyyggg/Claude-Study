package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"wscompute/internal/recoveredstation/proto"
	"wscompute/internal/recoveredstation/spool"
)

func (s *station) startJob(op operation) (any, error) {
	spec, err := scriptSetup(op)
	if err != nil {
		return nil, err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(random[:])
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if s.paused.Load() {
		return nil, rpcFailure{"paused", "station is paused"}
	}
	if s.jobParent.Err() != nil {
		return nil, rpcFailure{"canceled", "station is stopping"}
	}
	if len(s.running)+len(s.syncExec) >= 1 {
		return nil, rpcFailure{"busy", "station job queue is full"}
	}
	initial, err := s.spool.Start(id)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(s.jobParent, spec.timeout)
	s.running[id] = cancel
	s.jobWait.Add(1)
	go s.runJob(ctx, cancel, id, spec, op)
	return map[string]any{"job_id": id, "state": initial.State, "started_at": initial.StartedAt}, nil
}

func (s *station) trackExec(key string, cancel context.CancelFunc) error {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	if s.paused.Load() {
		return rpcFailure{"paused", "station is paused"}
	}
	if s.jobParent.Err() != nil {
		return rpcFailure{"canceled", "station is stopping"}
	}
	if len(s.running)+len(s.syncExec) >= 1 {
		return rpcFailure{"busy", "one computation at a time"}
	}
	if s.syncExec == nil {
		s.syncExec = make(map[string]context.CancelFunc)
	}
	s.syncExec[key] = cancel
	return nil
}

func (s *station) untrackExec(key string) {
	s.jobMu.Lock()
	delete(s.syncExec, key)
	s.jobMu.Unlock()
}

func (s *station) cancelJobs() {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	for _, cancel := range s.activeTasks {
		cancel()
	}
	for _, cancel := range s.running {
		cancel()
	}
	for _, cancel := range s.syncExec {
		cancel()
	}
}

func (s *station) runJob(ctx context.Context, cancel context.CancelFunc, id string, spec scriptSpec, op operation) {
	defer s.jobWait.Done()
	defer cancel()
	defer func() {
		s.jobMu.Lock()
		delete(s.running, id)
		s.jobMu.Unlock()
	}()
	start := time.Now()
	stdout := logWriter{wal: s.spool, id: id, stream: "stdout"}
	stderr := logWriter{wal: s.spool, id: id, stream: "stderr"}
	result, err := s.executeScript(ctx, spec, op, id, &stdout, &stderr)
	logErr := errors.Join(stdout.flush(), stderr.flush())
	state := "done"
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		state = "timeout"
	case ctx.Err() != nil:
		state = "canceled"
	case err != nil || result.Code != "" || logErr != nil:
		state = "failed"
	}
	if err != nil || result.Code == "interpreter_failed" {
		message := "script setup failed"
		var failure rpcFailure
		if errors.As(err, &failure) {
			message = failure.detail
		} else if result.Message != "" {
			message = result.Message
		}
		_ = s.spool.Append(id, "stderr", message)
	}
	if err := s.spool.Finish(id, state, result.ExitCode); err != nil {
		fmt.Fprintln(os.Stderr, "compute-station: cannot persist terminal job state")
		state = "io_error"
	}
	s.record(id, "job.finish", "script", state, start, result.ExitCode, map[string]any{"job_id": id, "lang": op.Lang, "uk_net": op.UKNet})
}

func (s *station) jobLogs(op operation) (spool.Log, error) {
	if op.JobID == "" || op.Limit < 0 {
		return spool.Log{}, rpcFailure{"bad_request", "job ID and a nonnegative limit are required"}
	}
	log, err := s.spool.Replay(op.JobID, op.After)
	if errors.Is(err, spool.ErrNotFound) {
		return spool.Log{}, rpcFailure{"job_not_found", "job not found"}
	}
	if err != nil {
		return spool.Log{}, err
	}
	limit := op.Limit
	if limit == 0 {
		limit = 200
	}
	size := 1024
	for i, line := range log.Lines[:min(len(log.Lines), limit)] {
		raw, err := proto.JSON(line)
		if err != nil {
			return spool.Log{}, err
		}
		size += len(raw) + 1
		if size >= proto.MaxFrame-256 {
			limit = i
			break
		}
	}
	log.Lines = log.Lines[:min(len(log.Lines), limit)]
	return log, nil
}

type logWriter struct {
	wal        *spool.Spool
	id, stream string
	prefix     []byte
	size       int
	last       byte
}

func (w *logWriter) Write(data []byte) (int, error) {
	total := len(data)
	for len(data) != 0 {
		line, rest, complete := bytes.Cut(data, []byte{'\n'})
		if len(line) != 0 {
			const maxLine = 64 << 10
			w.prefix = append(w.prefix, line[:min(len(line), maxLine-len(w.prefix))]...)
			w.size += len(line)
			w.last = line[len(line)-1]
		}
		if complete {
			if err := w.append(); err != nil {
				return total - len(rest), err
			}
		}
		data = rest
	}
	return total, nil
}

func (w *logWriter) append() error {
	n := w.size
	line := w.prefix
	if n != 0 && w.last == '\r' {
		n--
		line = line[:min(len(line), n)]
	}
	err := w.wal.AppendLine(w.id, w.stream, string(line), n)
	w.prefix, w.size, w.last = w.prefix[:0], 0, 0
	return err
}

func (w *logWriter) flush() error {
	if w.size != 0 {
		return w.append()
	}
	return nil
}

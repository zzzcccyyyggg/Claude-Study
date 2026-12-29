package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"time"

	"wscompute/station"
)

// Each owner serializes calls on its own two anonymous pipes. The caller
// always sets a deadline. A late line can never answer the next request.
type lineWorker struct {
	proc          *os.Process
	input, output *os.File
	scan          *bufio.Scanner
	done          chan struct{}
	closed        bool
}

var errWorker = errors.New("本机工作进程无响应")

func startLines(cmd *exec.Cmd, maxReply int) (*lineWorker, error) {
	childIn, write, e := os.Pipe()
	if e != nil {
		return nil, e
	}
	defer childIn.Close()
	read, childOut, e := os.Pipe()
	if e != nil {
		write.Close()
		return nil, e
	}
	defer childOut.Close()
	cmd.Stdin, cmd.Stdout = childIn, childOut
	if e = cmd.Start(); e != nil {
		write.Close()
		read.Close()
		return nil, e
	}
	w := &lineWorker{proc: cmd.Process, input: write, output: read, scan: bufio.NewScanner(read), done: make(chan struct{})}
	w.scan.Buffer(make([]byte, 4096), maxReply)
	go func() { _ = cmd.Wait(); close(w.done) }()
	return w, nil
}

func (w *lineWorker) connected() bool {
	if w == nil || w.closed {
		return false
	}
	select {
	case <-w.done:
		return false
	default:
		return true
	}
}

func (w *lineWorker) close() {
	if w == nil || w.closed {
		return
	}
	w.closed = true
	_ = w.input.Close()
	_ = w.output.Close()
	select {
	case <-w.done:
	case <-time.After(3 * time.Second):
		_ = w.proc.Kill()
		<-w.done
	}
}

func (w *lineWorker) call(ctx context.Context, q, result any) error {
	if ctx.Err() != nil || !w.connected() {
		return errWorker
	}
	stop := context.AfterFunc(ctx, func() { _ = w.proc.Kill() })
	ok := (q == nil || json.NewEncoder(w.input).Encode(q) == nil) && w.scan.Scan() && station.DecodeStrict(w.scan.Bytes(), result) == nil
	if !stop() || !ok {
		w.close()
		return errWorker
	}
	return nil
}

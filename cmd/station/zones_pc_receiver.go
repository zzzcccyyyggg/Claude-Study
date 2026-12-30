package main

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"wscompute/gate"
	"wscompute/mux"
	"wscompute/proto"
	"wscompute/station"
)

const receiverPrefix = "zones-recv-"
const receiverFile = "output.bin"

type receiveRequest struct {
	Grant     gate.DownloadGrant
	Interrupt bool
}

type receiveResult struct {
	Trace           []string
	OK, Interrupted bool
	Reused, Saved   int
	SavedBytes      int64
}

// Only anonymous pipes are multiplexed. A file stream cannot reach the
// command dispatcher, launch a job or select a path.
type receiverLane struct {
	*mux.Stream
	server bool
	mu     sync.Mutex
	timer  *time.Timer
}
type receiverAddr string

func (p receiverAddr) Network() string                     { return "pipe" }
func (p receiverAddr) String() string                      { return string(p) }
func (l *receiverLane) LocalAddr() net.Addr                { return receiverAddr("local") }
func (l *receiverLane) RemoteAddr() net.Addr               { return receiverAddr("peer") }
func (l *receiverLane) SetReadDeadline(t time.Time) error  { return l.SetDeadline(t) }
func (l *receiverLane) SetWriteDeadline(t time.Time) error { return l.SetDeadline(t) }
func (l *receiverLane) SetDeadline(t time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if !t.IsZero() {
		l.timer = time.AfterFunc(time.Until(t), func() { l.Stream.Close() })
	}
	return nil
}
func (l *receiverLane) Close() error {
	_ = l.SetDeadline(time.Time{})
	if l.server {
		return l.Stream.CloseWrite()
	}
	return l.Stream.Close()
}

func pcDownloadWorker() error {
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		if st, err := f.Stat(); err != nil || st.Mode()&os.ModeNamedPipe == 0 {
			return errWorker
		}
	}
	dir, err := os.Getwd()
	if err != nil || !strings.HasPrefix(filepath.Base(dir), receiverPrefix) {
		return errWorker
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	sess := mux.New(pipeLink(os.Stdin, os.Stdout), mux.Config{Initiator: true, ReadTimeout: 120 * time.Second, WriteTimeout: 30 * time.Second})
	defer sess.Close()
	ch := sess.Control()
	m, err := proto.ReadMsg(ch)
	var req receiveRequest
	if err != nil || m.T != "receive" || m.ID != 0 || station.DecodeStrict(m.Body, &req) != nil {
		return errWorker
	}
	state, err := gate.OpenLocalDownload(dir, receiverFile)
	if err != nil {
		return errWorker
	}
	open := func(ctx context.Context) (net.Conn, func()) {
		st, err := sess.Open(ctx, "xfer.pc")
		if err != nil {
			a, b := net.Pipe()
			b.Close()
			return a, func() { a.Close() }
		}
		c := &receiverLane{Stream: st}
		stop := context.AfterFunc(ctx, func() { c.Close() })
		return c, func() { stop(); c.Close() }
	}
	trace, reused, e := gate.ReceivePCDownload(ctx, req.Grant, state, open, req.Interrupt)
	saved, n := state.Progress()
	result := receiveResult{Trace: trace, OK: e == nil, Interrupted: gate.IsLocalDisconnect(e), Reused: reused, Saved: saved, SavedBytes: n}
	reply, err := proto.NewMsg("receipt", 0, result)
	if err != nil || proto.WriteMsg(ch, reply) != nil {
		return errWorker
	}
	ack, err := proto.ReadMsg(ch)
	if err != nil || ack.T != "received" || ack.ID != 0 {
		return errWorker
	}
	return nil
}

func runPCReceiver(ctx context.Context, cmd *exec.Cmd, req receiveRequest, serve func(net.Conn)) (receiveResult, error) {
	var result receiveResult
	in, err := cmd.StdinPipe()
	if err != nil {
		return result, errWorker
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return result, errWorker
	}
	defer out.Close()
	if err = cmd.Start(); err != nil {
		return result, errWorker
	}
	sess := mux.New(pipeLink(out, in), mux.Config{ReadTimeout: 120 * time.Second, WriteTimeout: 30 * time.Second})
	stop := context.AfterFunc(ctx, func() { sess.Close() })
	var all sync.WaitGroup
	all.Go(func() {
		var lanes sync.WaitGroup
		defer lanes.Wait()
		for range req.Grant.Lanes {
			st, e := sess.Accept(ctx)
			if e != nil {
				return
			}
			if st.Target() != "xfer.pc" || st.Confirm() != nil {
				sess.Close()
				return
			}
			lanes.Go(func() { serve(&receiverLane{Stream: st, server: true}) })
		}
	})
	completed := false
	defer func() {
		stop()
		sess.Close()
		all.Wait()
		if !completed {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	ch := sess.Control()
	m, e := proto.NewMsg("receive", 0, req)
	if e != nil {
		return result, errWorker
	}
	if e = proto.WriteMsg(ch, m); e != nil {
		return result, receiverLinkFailure(ctx, e)
	}
	resp, e := proto.ReadMsg(ch)
	if e != nil {
		return result, receiverLinkFailure(ctx, e)
	}
	if resp.T != "receipt" || resp.ID != 0 || station.DecodeStrict(resp.Body, &result) != nil {
		return result, errWorker
	}
	ack, _ := proto.NewMsg("received", 0, struct{}{})
	if e = proto.WriteMsg(ch, ack); e != nil {
		return result, receiverLinkFailure(ctx, e)
	}
	err = cmd.Wait()
	completed = true
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, gate.ErrLocalStreamsBroken
	}
	return result, nil
}

func receiverLinkFailure(ctx context.Context, e error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(e, io.EOF) || errors.Is(e, io.ErrUnexpectedEOF) || errors.Is(e, io.ErrClosedPipe) || errors.Is(e, net.ErrClosed) {
		return gate.ErrLocalStreamsBroken
	}
	return errWorker
}

type receiveInterrupt struct{}

func validReceiveTrace(info gate.DownloadGrant, r receiveResult) bool {
	n := station.FolderBlocks(info.Size)
	if r.Reused < 0 || r.Reused > n || r.Saved < 0 || r.Saved > n || r.SavedBytes < 0 || r.SavedBytes > info.Size ||
		r.Interrupted && r.OK || len(r.Trace) < info.Lanes || len(r.Trace) > info.Lanes*2+n+1 {
		return false
	}
	for _, op := range r.Trace[:info.Lanes] {
		if op != "xfer.pc" {
			return false
		}
	}
	ops := r.Trace[info.Lanes:]
	if r.OK {
		if r.Saved != 0 || r.SavedBytes != 0 || len(ops) < 1 || ops[len(ops)-1] != "sum" {
			return false
		}
		ops = ops[:len(ops)-1]
		if len(ops) < n-r.Reused {
			return false
		}
	} else if len(ops) > 0 && ops[len(ops)-1] == "sum" {
		ops = ops[:len(ops)-1]
	}
	return !slices.ContainsFunc(ops, func(op string) bool { return op != "want" })
}

type receiverScratch struct {
	dir  string
	info os.FileInfo
}

// Never follow a replaced job directory, even when it has the right name.
func (p receiverScratch) open() (*os.Root, error) {
	before, e := os.Lstat(p.dir)
	if e != nil || !before.IsDir() || before.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return nil, errWorker
	}
	r, e := os.OpenRoot(p.dir)
	if e != nil {
		return nil, errWorker
	}
	st, e := r.Stat(".")
	if e != nil || !os.SameFile(st, p.info) {
		r.Close()
		return nil, errWorker
	}
	return r, nil
}
func newReceiverScratch() (receiverScratch, error) {
	dir, e := os.MkdirTemp("", receiverPrefix)
	if e != nil {
		return receiverScratch{}, e
	}
	f, e := os.Open(dir)
	if e != nil {
		_ = os.Remove(dir)
		return receiverScratch{}, e
	}
	info, e := f.Stat()
	f.Close()
	if e != nil {
		_ = os.Remove(dir)
		return receiverScratch{}, e
	}
	return receiverScratch{dir: dir, info: info}, nil
}

func (s *localSlot) clearReceiver(id string) {
	p, ok := s.receivers[id]
	if !ok {
		return
	}
	r, e := p.open()
	if e != nil {
		return
	}
	// Delete only the receiver's own files. Keep the record for another
	// cleanup attempt if a file is busy or the directory isn't ours.
	for _, name := range []string{receiverFile, receiverFile + ".传输中", receiverFile + ".传输中.json"} {
		if err := r.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			r.Close()
			return
		}
	}
	r.Close()
	st, e := os.Lstat(p.dir)
	if e == nil && os.SameFile(st, p.info) && os.Remove(p.dir) == nil {
		delete(s.receivers, id)
	}
}

// The station is long-lived. A new receiver gets only its own job's
// scratch directory, so reopening the same job can recover checked blocks.
func (s *localSlot) receiveOutput(ctx context.Context, t *labTask, file station.OutputFile) ([]byte, []string, error) {
	if s.receivers == nil {
		s.receivers = make(map[string]receiverScratch)
	}
	scratch, ok := s.receivers[t.ID]
	if !ok {
		var e error
		scratch, e = newReceiverScratch()
		if e != nil {
			return nil, nil, e
		}
		s.receivers[t.ID] = scratch
	}
	interrupt := ctx.Value(receiveInterrupt{}) == true
	receive := func(ctx context.Context, info gate.DownloadGrant, serve func(net.Conn)) ([]byte, []string, error) {
		exe, e := os.Executable()
		if e != nil {
			return nil, nil, errWorker
		}
		cmd := exec.CommandContext(ctx, exe, "-offline-pc-receiver")
		bound, e := scratch.open()
		if e != nil {
			return nil, nil, errWorker
		}
		defer bound.Close()
		cmd.Dir = scratch.dir
		response, e := runPCReceiver(ctx, cmd, receiveRequest{Grant: info, Interrupt: interrupt}, serve)
		if e != nil {
			return nil, nil, e
		}
		if !validReceiveTrace(info, response) {
			return nil, nil, errWorker
		}
		t.ReceiverProcess = true
		t.Reused = response.Reused
		if response.Interrupted {
			t.Saved, t.SavedBytes = response.Saved, response.SavedBytes
			return nil, response.Trace, gate.ErrLocalStreamsBroken
		}
		if !response.OK {
			return nil, response.Trace, errors.New("成果下载或校验失败")
		}
		root, e := scratch.open()
		if e != nil {
			return nil, response.Trace, e
		}
		defer root.Close()
		st, e := root.Lstat(receiverFile)
		if e != nil || !st.Mode().IsRegular() || st.Size() != file.Bytes {
			return nil, response.Trace, errWorker
		}
		f, e := root.Open(receiverFile)
		if e != nil {
			return nil, response.Trace, e
		}
		defer f.Close()
		data, e := io.ReadAll(io.LimitReader(f, file.Bytes+1))
		if e != nil || int64(len(data)) != file.Bytes {
			return nil, response.Trace, errWorker
		}
		return data, response.Trace, nil
	}
	data, trace, err := s.gateway.GetLocalBlocksVia(ctx, s.seq, file.Path, file.Bytes, receive)
	if !gate.IsLocalDisconnect(err) && !errors.Is(err, gate.ErrLocalBusy) && ctx.Err() == nil {
		s.clearReceiver(t.ID)
	}
	return data, trace, err
}

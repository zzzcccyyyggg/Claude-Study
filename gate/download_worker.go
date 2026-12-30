package gate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

// DownloadGrant is passed only along the private control pipe to the
// receiving process. It never appears in user-facing request traces.
type DownloadGrant struct {
	Path     string
	Size     int64
	Modified time.Time
	Token    string
	Lanes    int
	Zlib     bool
}

type receiverLink struct {
	open              func(context.Context) (net.Conn, func())
	allowed           func() bool
	downloadWireError func(context.Context, error) error
}

// PCReceiver launches one short-lived receiver and joins its streams. Each
// server endpoint is valid only for the given download, never a new command.
type PCReceiver func(context.Context, DownloadGrant, func(net.Conn)) ([]byte, []string, error)

func (r *Replay) GetLocalBlocksVia(ctx context.Context, id uint64, path string, expected int64, worker PCReceiver) ([]byte, []string, error) {
	if worker == nil {
		return nil, nil, errors.New("缺少本机下载进程")
	}
	return r.getLocalBlocks(ctx, id, path, expected, nil, worker)
}

func (r *Replay) receiveFromWorker(ctx context.Context, info DownloadGrant, worker PCReceiver) ([]byte, []string, error) {
	sums := make(chan proto.SumReply, 1)
	ctx = context.WithValue(ctx, localDownload{}, sums)
	// The receiver must obey the same delivered-policy restrictions as
	// any other PC lane. Only standalone local stations lack a control.
	controlPC := r.control
	if controlPC == nil {
		controlPC = &control{replay: r}
	}
	// A throttled attachment may only show up as a closed receiver
	// stream in the child. Preserve the gate's own refusal independently.
	var throttled atomic.Bool
	serve := func(conn net.Conn) {
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		if conn.SetDeadline(time.Now().Add(120*time.Second)) != nil {
			return
		}
		first, err := proto.ReadMsg(conn)
		var a proto.XferAttach
		if err != nil || first.ID != 0 || first.T != "xfer.pc" || station.DecodeStrict(first.Body, &a) != nil ||
			a.Xfer != info.Token || a.N < 0 || a.N >= info.Lanes {
			return
		}
		if !r.window.allow() {
			throttled.Store(true)
			reply, _ := tooManyRequests(first)
			_ = proto.WriteMsg(conn, reply)
			return
		}
		controlPC.serveXfer(ctx, conn, first)
	}
	data, trace, err := worker(ctx, info, serve)
	if err != nil {
		if throttled.Load() {
			err = ErrLocalBusy
		}
		return nil, trace, r.downloadWireError(ctx, err)
	}
	// The process cannot attest its own bytes. Match the original station's
	// single whole-file reply observed by the gate before allowing publication.
	select {
	case answer := <-sums:
		if answer.Size == info.Size && int64(len(data)) == info.Size && answer.Sha256 == fmt.Sprintf("%x", sha256.Sum256(data)) {
			return data, trace, nil
		}
	default:
	}
	return nil, trace, errors.New("下载进程返回的文件与算力站回执不一致")
}

// ReceivePCDownload runs the same block protocol in a separate process.
// A bounded interruption is available to the offline test harness only.
// The caller reads the final file after this function reports success.
func ReceivePCDownload(ctx context.Context, info DownloadGrant, state *LocalDownloadState, open func(context.Context) (net.Conn, func()), interrupt bool) ([]string, int, error) {
	rel, e := station.CleanRel(info.Path)
	if e != nil || rel == "" || rel != info.Path || state == nil || state.dir == "" || open == nil || info.Token == "" || info.Size <= station.InlineBytes || info.Size > LocalAttachmentLimit || info.Lanes < 1 || info.Lanes > station.MaxConnections {
		return nil, 0, errors.New("接收进程参数不符")
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if err := state.prepareLocked(info.Path, info.Size, info.Modified); err != nil {
		return nil, 0, err
	}
	reused := 0
	for _, b := range state.blocks {
		if len(b) > 0 {
			reused++
		}
	}
	state.stopAfterOne = interrupt
	defer func() { state.stopAfterOne = false; state.stopped = false }()
	link := receiverLink{open, func() bool { return ctx.Err() == nil }, func(ctx context.Context, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}}
	var trace []string
	data, err := link.receiveLocalFile(ctx, info.Token, info.Lanes, state, info.Zlib, &trace)
	if err != nil {
		return trace, reused, err
	}
	if err = ctx.Err(); err != nil {
		return trace, reused, err
	}
	if err = state.finishLocked(data); err != nil {
		return trace, reused, err
	}
	state.resetLocked()
	return trace, reused, nil
}

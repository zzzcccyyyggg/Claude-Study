package gate

import (
	"context"
	"errors"
	"net"
	"slices"
	"time"

	"wscompute/proto"
	"wscompute/vmproto"
)

// Recheck after blocking reads. A running VM or a grant can disappear
// between two frames on the same data lane.
func (c *control) projectLaneReady() bool {
	st := c.ready(c.replay.status())
	return st.Online && !st.Paused && st.VMState == "running" &&
		st.VMSyncSupported && slices.Contains(st.Effective, "native")
}

// The client waits for one final ok/error on this data lane. Only actual
// reads or acknowledged blobs justify sending a progress frame. In particular
// there is no ticker that could keep a stalled operation alive indefinitely.
func (c *control) commitProjectStream(ctx context.Context, conn net.Conn, req proto.Msg, q *upload,
	send func(proto.Msg, string, any) error, now func() time.Time) {
	r := c.replay
	var broken bool
	write := func(kind string, body any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := conn.SetWriteDeadline(time.Now().Add(120 * time.Second)); err != nil {
			broken = true
			return err
		}
		err := send(req, kind, body)
		if err != nil {
			broken = true
		}
		return err
	}
	last := now()
	progress := func(verified int64) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		stamp := now()
		if stamp.Sub(last) < 5*time.Second {
			return nil
		}
		if !c.projectLaneReady() {
			return errors.New("同步不可用")
		}
		last = stamp
		return write("progress", proto.Progress{Done: verified})
	}
	var body proto.ErrorBody
	deliver := func(off int64, data []byte, final bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !c.projectLaneReady() {
			return errors.New("同步不可用")
		}
		blob := vmproto.ProjectSyncRequest{Op: "blob", Project: q.Project, ID: q.ID, Hash: q.Hash, Offset: off, Data: data, Final: final}
		resp, err := r.syncOp(ctx, req.ID, blob)
		if err != nil {
			return err
		}
		c.emitTraffic(Traffic{Request: "sync.project", Response: resp.T, Op: "xfer.blob", Offset: &off, Bytes: len(data), Final: final})
		if resp.T != "reply" {
			if resp.T == "error" {
				_ = resp.Decode(&body)
			}
			return errors.New("分块未提交")
		}
		if final {
			return nil
		}
		// The check byte count is already complete. A slow blob transfer
		// may repeat it but never adds transferred bytes to that count.
		return progress(q.Size)
	}
	if err := q.batch.DeliverWithProgress(progress, deliver); err != nil {
		if broken || ctx.Err() != nil {
			return
		}
		if body.Code == "" {
			body = proto.ErrorBody{Code: "sync", Msg: "项目文件不完整、校验失败或无法提交"}
		}
		_ = write("error", body)
		return
	}
	stat := proto.XferStat{Kind: "sync.put", Bytes: q.Size, Ms: max(1, time.Since(q.created).Milliseconds()), At: time.Now().UTC().Format(time.RFC3339)}
	r.peer.mu.Lock()
	r.peer.lastXfer = &stat
	r.peer.mu.Unlock()
	_ = write("ok", struct{}{})
}

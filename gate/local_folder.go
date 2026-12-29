package gate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

// LocalAttachmentLimit is the per-file limit of the offline communication
// bridge. It does not change folder protocol limits for other clients.
const LocalAttachmentLimit = 20 << 20

// RecordLocalInline updates the same status field as a completed chunked
// transfer. A subsequent inline upload/download must supersede that record.
func (r *Replay) RecordLocalInline(kind string, size int, started time.Time) {
	if r.peer == nil || (kind != "get" && kind != "put") || size <= 0 || size > station.InlineBytes {
		return
	}
	r.recordFolderTransfer(kind, int64(size), started)
}

func (r *Replay) recordFolderTransfer(kind string, size int64, started time.Time) {
	stat := proto.XferStat{Kind: kind, Bytes: size, Ms: max(1, time.Since(started).Milliseconds()), At: time.Now().UTC().Format(time.RFC3339)}
	r.peer.mu.Lock()
	r.peer.lastXfer = &stat
	r.peer.mu.Unlock()
}

func localFolderError(m proto.Msg) error {
	var body proto.ErrorBody
	if m.T == "error" && m.Decode(&body) == nil {
		return fmt.Errorf("%s %s", body.Code, body.Msg)
	}
	return errors.New("分块传输回复无效")
}

// PutLocalBlocks stages one large attachment on an already attached local
// station. Metadata follows the regular put path. Only the PC data connection
// is supplied here, using an anonymous in-memory pipe and the normal handler.
func (r *Replay) PutLocalBlocks(ctx context.Context, id uint64, path string, data []byte) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rel, err := station.CleanRel(path)
	if err != nil || rel == "" || rel != path || id == 0 || len(data) <= station.InlineBytes || len(data) > LocalAttachmentLimit {
		return nil, errors.New("文件分块参数无效")
	}
	size := int64(len(data))
	m, err := proto.NewMsg("put", id, proto.PutReq{Path: path, Size: size, Sha256: fmt.Sprintf("%x", sha256.Sum256(data))})
	if err != nil {
		return nil, err
	}
	trace := []string{"put"}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Finish the bounded metadata exchange even on cancellation. Its reply
	// identifies the station reservation which must then be released.
	response, err := r.Handle(m)
	if err != nil {
		return trace, err
	}
	var grant struct{ Xfer string }
	if response.ID != id || response.T != "reply" || response.Decode(&grant) != nil {
		return trace, localFolderError(response)
	}
	// A malformed resume table, cancellation or rejected attachment may
	// leave an unclaimed grant. Once attached, serveXfer owns its release.
	if grant.Xfer != "" {
		defer r.abandonLocalFolder(grant.Xfer, "put")
	}
	var put proto.PutReply
	if response.Decode(&put) != nil {
		return trace, localFolderError(response)
	}
	if put.Xfer == "" {
		if put.Done || put.Same {
			return trace, ctx.Err()
		}
		return trace, errors.New("算力站没有返回传输编号")
	}
	have := make([]bool, station.FolderBlocks(size))
	if put.Done || put.Same || station.ExpandRanges(put.Have, have) != nil {
		return trace, errors.New("分块登记无效")
	}
	if err = ctx.Err(); err != nil {
		return trace, err
	}
	client, closeLane := r.localFolderLane(ctx)
	defer closeLane()
	// A single lane is sufficient for every missing block, including the
	// commit-only case. Do not expose station transfer identifiers in traces.
	attach, err := proto.NewMsg("xfer.pc", 0, proto.XferAttach{Xfer: put.Xfer, N: 0})
	if err != nil {
		return trace, err
	}
	trace = append(trace, attach.T)
	if err = proto.WriteMsg(client, attach); err != nil {
		return trace, err
	}
	for i, present := range have {
		if present {
			continue
		}
		if err = ctx.Err(); err != nil {
			return trace, err
		}
		start := i * station.ChunkSize
		block := data[start : start+station.FolderChunk(size, i)]
		header := proto.ChunkHdr{I: i, Sha256: fmt.Sprintf("%x", sha256.Sum256(block))}
		payload := block
		if slices.Contains(put.Z, "zlib") {
			if compressed := compressChunk(block); compressed != nil {
				payload = compressed
				header.Z, header.N = "zlib", len(compressed)
			}
		}
		trace = append(trace, "chunk")
		reply, e := localFolderExchange(ctx, client, "chunk", header, payload, "ok")
		if e != nil {
			return trace, e
		}
		var ack struct {
			I *int `json:"i"`
		}
		if reply.Decode(&ack) != nil || ack.I == nil || *ack.I != i {
			return trace, errors.New("分块回执序号不一致")
		}
	}
	trace = append(trace, "commit")
	reply, err := localFolderExchange(ctx, client, "commit", struct{}{}, nil, "ok")
	if err == nil && station.DecodeStrict(reply.Body, &struct{}{}) != nil {
		err = errors.New("提交回执无效")
	}
	return trace, err
}

func (r *Replay) localFolderLane(ctx context.Context) (net.Conn, func()) {
	c := r.control
	if c == nil {
		c = &control{replay: r}
	}
	client, server := net.Pipe()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		c.servePc(ctx, server)
	}()
	stop := context.AfterFunc(ctx, func() { client.Close() })
	return client, func() { stop(); client.Close(); <-stopped }
}

func (r *Replay) abandonLocalFolder(token, kind string) {
	r.transfers.mu.Lock()
	u := r.transfers.slots[token]
	abandoned := u != nil && u.folder == kind && u.joined == 0
	if abandoned {
		delete(r.transfers.slots, token)
	}
	r.transfers.mu.Unlock()
	if abandoned {
		r.releaseFolder(token)
	}
}

// A refusal can arrive before the receiver reads the binary payload. Read
// concurrently to avoid blocking two writers on the unbuffered pipe.
func localFolderExchange(ctx context.Context, c net.Conn, kind string, body any, payload []byte, expect string) (proto.Msg, error) {
	if err := ctx.Err(); err != nil {
		return proto.Msg{}, err
	}
	m, err := proto.NewMsg(kind, 0, body)
	if err != nil {
		return proto.Msg{}, err
	}
	sent := make(chan error, 1)
	go func() {
		e := proto.WriteMsg(c, m)
		if e == nil && len(payload) != 0 {
			n, writeErr := c.Write(payload)
			e = writeErr
			if n != len(payload) && e == nil {
				e = io.ErrShortWrite
			}
		}
		if e != nil {
			c.Close()
		}
		sent <- e
	}()
	reply, err := proto.ReadMsg(c)
	if err != nil || reply.T != expect {
		c.Close()
	}
	writeErr := <-sent
	if e := ctx.Err(); e != nil {
		return reply, e
	}
	if err != nil {
		return reply, err
	}
	if reply.ID != 0 || reply.T != expect {
		return reply, localFolderError(reply)
	}
	return reply, writeErr
}

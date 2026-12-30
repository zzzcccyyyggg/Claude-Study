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

// A marker on the private pipe only. Neither an ordinary PC nor the station
// can claim to have verified a local download through a wire field.
type localDownload struct{}

// GetLocalBlocks retrieves one known-size file through the ordinary PC
// get/want/sum path. No prefix of an incomplete download is ever returned.
func (r *Replay) GetLocalBlocks(ctx context.Context, id uint64, path string, expected int64) ([]byte, []string, error) {
	return r.GetLocalBlocksResume(ctx, id, path, expected, nil)
}

// IsLocalDisconnect reports a lost local pipe or station session. A refusal,
// a bad payload or a caller cancelling a request is not a reason to reconnect.
func IsLocalDisconnect(err error) bool {
	return err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		(localStreamLost(err) || errors.Is(err, ErrLocalStreamsBroken) || errors.Is(err, ErrCommitUnconfirmed))
}

// The gate sends an error frame when the upstream station connection dies.
// Never infer a disconnect from station-supplied error text or error codes.
func (r *Replay) downloadWireError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if r.peer != nil && r.peer.sess != nil {
		select {
		case <-r.peer.sess.Done():
			return ErrLocalStreamsBroken
		default:
		}
	}
	return err
}

// GetLocalBlocksResume requests a fresh grant each time and only reuses
// verified blocks for the same file. State is exclusive to one download
// at a time. Passing nil gives a one-shot transfer.
func (r *Replay) GetLocalBlocksResume(ctx context.Context, id uint64, path string, expected int64, state *LocalDownloadState) ([]byte, []string, error) {
	return r.getLocalBlocks(ctx, id, path, expected, state, nil)
}

func (r *Replay) getLocalBlocks(ctx context.Context, id uint64, path string, expected int64, state *LocalDownloadState, worker PCReceiver) ([]byte, []string, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	rel, err := station.CleanRel(path)
	if err != nil || rel == "" || rel != path || id == 0 || expected <= station.InlineBytes || expected > LocalAttachmentLimit {
		return nil, nil, errors.New("文件分块参数无效")
	}
	m, err := proto.NewMsg("get", id, proto.GetReq{Path: path, Max: expected})
	if err != nil {
		return nil, nil, err
	}
	if state == nil {
		state = &LocalDownloadState{}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	trace := []string{"get"}
	if !r.window.allow() {
		reply, _ := tooManyRequests(m)
		return nil, trace, localFolderError(reply)
	}
	started := time.Now()
	reply, err := r.dispatch(ctx, m)
	if err != nil {
		return nil, trace, r.downloadWireError(ctx, err)
	}
	// Capture the grant before decoding optional fields. Even malformed
	// metadata can describe an open file on the station.
	var grant struct{ Xfer string }
	if reply.ID != id || reply.T != "reply" || reply.Decode(&grant) != nil || grant.Xfer == "" {
		return nil, trace, r.downloadWireError(ctx, localFolderError(reply))
	}
	defer r.abandonLocalFolder(grant.Xfer, "get")
	var meta struct {
		Xfer         string
		Size         int64
		MTime        time.Time
		Conns, Chunk int
		Z            []string
	}
	if station.DecodeStrict(reply.Body, &meta) != nil || meta.Size != expected || meta.Xfer != grant.Xfer ||
		meta.Chunk != station.ChunkSize || meta.Conns < 1 || meta.Conns > station.MaxConnections {
		return nil, trace, errors.New("下载分块登记无效")
	}
	if err = ctx.Err(); err != nil {
		return nil, trace, err
	}
	info := DownloadGrant{Path: path, Size: expected, Modified: meta.MTime, Token: grant.Xfer, Lanes: meta.Conns, Zlib: slices.Contains(meta.Z, "zlib")}
	var data []byte
	if worker != nil {
		var more []string
		data, more, err = r.receiveFromWorker(ctx, info, worker)
		trace = append(trace, more...)
	} else {
		if err = state.prepareLocked(path, expected, meta.MTime); err != nil {
			return nil, trace, err
		}
		link := receiverLink{r.localFolderLane, func() bool { return folderAllowed(r.control.ready(r.status())) }, r.downloadWireError}
		data, err = link.receiveLocalFile(ctx, info.Token, meta.Conns, state, info.Zlib, &trace)
	}
	if ctx.Err() != nil {
		return nil, trace, ctx.Err()
	}
	if err != nil {
		return nil, trace, err
	}
	if !folderAllowed(r.control.ready(r.status())) {
		return nil, trace, r.downloadWireError(ctx, errors.New("文件传输不可用"))
	}
	if worker == nil {
		if err = state.finishLocked(data); err != nil {
			return nil, trace, err
		}
		state.resetLocked()
	}
	r.recordFolderTransfer("get", expected, started)
	return data, trace, nil
}

func (r receiverLink) receiveLocalFile(ctx context.Context, token string, conns int, state *LocalDownloadState, compressed bool, trace *[]string) ([]byte, error) {
	size := state.size
	var missing []int
	for i, block := range state.blocks {
		if len(block) != station.FolderChunk(size, i) {
			missing = append(missing, i)
		}
	}
	receive := func(ctx context.Context, client net.Conn, i int) error {
		want := proto.ChunkHdr{I: i}
		if compressed {
			want.Z = "zlib"
		}
		reply, err := localFolderExchange(ctx, client, "want", want, nil, "chunk")
		if err != nil {
			return r.downloadWireError(ctx, err)
		}
		block, err := localDownloadChunk(client, reply, i, station.FolderChunk(size, i), compressed)
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if !r.allowed() {
			return r.downloadWireError(ctx, errors.New("文件传输不可用"))
		}
		return state.storeBlock(i, block)
	}

	// Even a complete resume record needs an authenticated sum from the
	// station. Only the coordinator reads the assembled blocks, after join.
	var data []byte
	verify := func(ctx context.Context, client net.Conn) error {
		*trace = append(*trace, "sum")
		reply, err := localFolderExchange(ctx, client, "sum", struct{}{}, nil, "ok")
		if err != nil {
			return r.downloadWireError(ctx, err)
		}
		data = make([]byte, 0, size)
		for _, block := range state.blocks {
			data = append(data, block...)
		}
		var sum proto.SumReply
		if station.DecodeStrict(reply.Body, &sum) != nil || sum.Size != size || int64(len(data)) != size ||
			sum.Sha256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
			state.discardLocked()
			state.resetLocked()
			return errors.New("下载文件大小或校验不符")
		}
		return nil
	}
	ctx = context.WithValue(ctx, localDownload{}, true)
	if err := runStreamWorkers(ctx, token, conns, missing, "want", trace, receive, verify, r.open, r.allowed); err != nil {
		return nil, err
	}
	return data, nil
}

func localDownloadChunk(src io.Reader, reply proto.Msg, index, length int, compressed bool) ([]byte, error) {
	var head chunkHeader
	if station.DecodeStrict(reply.Body, &head) != nil || head.Index == nil || *head.Index != index || (!compressed && head.Z != "") {
		return nil, errors.New("下载分块回复无效")
	}
	return readChunk(src, head, length)
}

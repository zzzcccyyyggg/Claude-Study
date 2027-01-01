package gate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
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

// ErrLocalBusy is a temporary refusal, not a terminal job outcome.
var ErrLocalBusy = errors.New("算力站正忙，请稍后再试")

func localFolderError(m proto.Msg) error {
	var body proto.ErrorBody
	if m.T == "error" && m.Decode(&body) == nil {
		if body.Code == "busy" {
			return ErrLocalBusy
		}
		return fmt.Errorf("%s %s", body.Code, body.Msg)
	}
	return errors.New("分块传输回复无效")
}

// A lost commit reply is ambiguous. The station may already have made
// the upload visible. Never retransmit the final operation automatically.
var ErrCommitUnconfirmed = errors.New("连接已断开，无法确认文件是否已经提交")

// ErrUploadInterrupted reports the requested stop after one new block
// acknowledgment. The station still owns its partial file, never a commit.
var ErrUploadInterrupted = errors.New("上传已在确认一个新块后中断")

// UploadProgress counts only the station's initial Have and confirmed
// blocks. A lost acknowledgment may leave more data on the station than
// these counters indicate. Only a fresh put can establish the next Have.
type UploadProgress struct {
	ReusedBlocks int
	SavedBlocks  int
	SavedBytes   int64
	Resumable    bool
}

// PutLocalBlocks stages one large attachment on an already attached local
// station. Every negotiated lane uses an anonymous pipe and the normal PC
// handler. A later explicit call resumes via the station's verified Have.
func (r *Replay) PutLocalBlocks(ctx context.Context, id uint64, path string, data []byte) ([]string, error) {
	trace, _, err := r.PutLocalBlocksProgress(ctx, id, path, data, false)
	return trace, err
}

// PutLocalBlocksProgress optionally stops after the first new block.
// Retry explicitly with the same station, path and bytes and a fresh ID.
// Already complete registrations (all blocks present) proceed to commit.
func (r *Replay) PutLocalBlocksProgress(ctx context.Context, id uint64, path string, data []byte, interrupt bool) (trace []string, progress UploadProgress, err error) {
	trace, err = r.putLocalBlocks(ctx, id, path, data, interrupt, &progress, false, nil)
	return
}

// LocalPutResult carries the station registration decision. From must
// never be shown outside the caller's own visible folder.
type LocalPutResult struct {
	Same bool
	From string
}

// PutLocalFile uses the same registration and stream validation as ordinary
// uploads. Only an explicit request from the folder owner allows replacement.
func (r *Replay) PutLocalFile(ctx context.Context, id uint64, path string, data []byte, force bool) ([]string, LocalPutResult, error) {
	var result LocalPutResult
	trace, err := r.putLocalBlocks(ctx, id, path, data, false, &UploadProgress{}, force, &result)
	return trace, result, err
}

func (r *Replay) putLocalBlocks(ctx context.Context, id uint64, path string, data []byte, interrupt bool, progress *UploadProgress, force bool, result *LocalPutResult) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rel, err := station.CleanRel(path)
	if err != nil || rel == "" || rel != path || id == 0 || len(data) <= station.InlineBytes || len(data) > LocalAttachmentLimit {
		return nil, errors.New("文件分块参数无效")
	}
	size := int64(len(data))
	m, err := proto.NewMsg("put", id, proto.PutReq{Path: path, Size: size, Force: force, Sha256: fmt.Sprintf("%x", sha256.Sum256(data))})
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
	put, missing, err := localUploadPlan(response, size)
	if err != nil {
		return trace, err
	}
	if result != nil {
		result.Same, result.From = put.Same, put.From
	}
	progress.ReusedBlocks = station.FolderBlocks(size) - len(missing)
	progress.SavedBlocks = progress.ReusedBlocks
	progress.SavedBytes = size
	for _, i := range missing {
		progress.SavedBytes -= int64(station.FolderChunk(size, i))
	}
	if put.Xfer == "" {
		return trace, ctx.Err()
	}
	if interrupt && len(missing) > 0 {
		// Open every requested lane but offer just one block. This makes
		// the interruption point independent of goroutine scheduling.
		missing = missing[:1]
	}
	var confirmed sync.Mutex
	compress := slices.Contains(put.Z, "zlib")
	send := func(ctx context.Context, c net.Conn, i int) error {
		start := i * station.ChunkSize
		block := data[start : start+station.FolderChunk(size, i)]
		if err := sendLocalChunk(ctx, c, i, block, compress); err != nil {
			return err
		}
		confirmed.Lock()
		progress.SavedBlocks++
		progress.SavedBytes += int64(len(block))
		confirmed.Unlock()
		if interrupt {
			return ErrUploadInterrupted
		}
		return nil
	}
	commit := func(ctx context.Context, c net.Conn) error {
		trace = append(trace, "commit")
		reply, e := localFolderExchange(ctx, c, "commit", struct{}{}, nil, "ok")
		if IsLocalDisconnect(e) {
			return ErrCommitUnconfirmed
		}
		if e == nil && station.DecodeStrict(reply.Body, &struct{}{}) != nil {
			e = errors.New("提交回执无效")
		}
		return e
	}
	wire := context.WithValue(ctx, localUpload{}, true)
	err = r.runLocalStreams(wire, put.Xfer, put.Conns, missing, "chunk", &trace, send, commit)
	// The station can disappear after the last block acknowledgment
	// but before the pre-commit authorization check. No commit was sent.
	if errors.Is(err, errStreamsNotAllowed) && r.localUploadClosed(wire) {
		err = ErrLocalStreamsBroken
	}
	if errors.Is(err, ErrUploadInterrupted) || errors.Is(err, ErrLocalStreamsBroken) {
		if ctx.Err() != nil {
			return trace, ctx.Err()
		}
		status := r.control.ready(r.status())
		if !folderAllowed(status) && !r.localUploadClosed(wire) {
			return trace, errStreamsNotAllowed
		}
		progress.Resumable = true
	}
	return trace, err
}

// Decode the interval shape explicitly. Go's [2]int decoder silently
// supplies zeros or truncates extra endpoints, potentially skipping a block.
func localUploadPlan(reply proto.Msg, size int64) (proto.PutReply, []int, error) {
	var grant struct {
		Done, Same   bool
		From, Xfer   string
		Conns, Chunk int
		Have         [][]*int
		Z            []string
	}
	bad := errors.New("分块登记无效")
	if station.DecodeStrict(reply.Body, &grant) != nil {
		return proto.PutReply{}, nil, bad
	}
	put := proto.PutReply{Done: grant.Done, Same: grant.Same, Xfer: grant.Xfer, From: grant.From, Conns: grant.Conns, Chunk: grant.Chunk, Z: grant.Z}
	if put.Xfer == "" {
		if put.Done == put.Same || put.Chunk != 0 || put.Conns != 0 || len(grant.Have) != 0 || len(put.Z) != 0 || put.Same && put.From != "" {
			return put, nil, bad
		}
		return put, nil, nil
	}
	count := station.FolderBlocks(size)
	if put.Done || put.Same || put.From != "" || put.Chunk != station.ChunkSize || put.Conns < 1 || put.Conns > station.MaxConnections || len(grant.Have) > count {
		return put, nil, bad
	}
	for _, interval := range grant.Have {
		if len(interval) != 2 || interval[0] == nil || interval[1] == nil {
			return put, nil, bad
		}
		put.Have = append(put.Have, [2]int{*interval[0], *interval[1]})
	}
	have := make([]bool, count)
	if station.ExpandRanges(put.Have, have) != nil {
		return put, nil, bad
	}
	var missing []int
	for i, ok := range have {
		if !ok {
			missing = append(missing, i)
		}
	}
	return put, missing, nil
}

// OpenLocalPC returns the PC end of a private, in-process connection to
// this replay's control handler. Call the returned function to close the
// connection and wait for pending handlers. It opens no listening socket.
func (r *Replay) OpenLocalPC(ctx context.Context) (net.Conn, func()) {
	return r.localFolderLane(ctx)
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
	for err == nil && reply.T == "progress" && (kind == "commit" || kind == "sum") {
		var count struct {
			Done *int64 `json:"done"`
		}
		if reply.ID != 0 || station.DecodeStrict(reply.Body, &count) != nil || count.Done == nil || *count.Done < 0 {
			err = errors.New("文件校验进度无效")
			break
		}
		reply, err = proto.ReadMsg(c)
	}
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

// Folder uploads and project transfers use the same frame and block receipt.
func sendLocalChunk(ctx context.Context, c net.Conn, i int, block []byte, compress bool) error {
	header := proto.ChunkHdr{I: i, Sha256: fmt.Sprintf("%x", sha256.Sum256(block))}
	payload := block
	if compress {
		if encoded := compressChunk(block); encoded != nil {
			payload = encoded
			header.Z, header.N = "zlib", len(encoded)
		}
	}
	reply, e := localFolderExchange(ctx, c, "chunk", header, payload, "ok")
	if e != nil {
		return e
	}
	var ack struct {
		I *int `json:"i"`
	}
	if station.DecodeStrict(reply.Body, &ack) != nil || ack.I == nil || *ack.I != i {
		return errors.New("分块回执序号不一致")
	}
	return nil
}

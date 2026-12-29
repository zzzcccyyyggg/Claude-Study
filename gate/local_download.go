package gate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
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
	trace := []string{"get"}
	if !r.window.allow() {
		reply, _ := tooManyRequests(m)
		return nil, trace, localFolderError(reply)
	}
	started := time.Now()
	reply, err := r.dispatch(ctx, m)
	if err != nil {
		return nil, trace, err
	}
	// Capture the grant before decoding optional fields. Even malformed
	// metadata can describe an open file on the station.
	var grant struct{ Xfer string }
	if reply.ID != id || reply.T != "reply" || reply.Decode(&grant) != nil || grant.Xfer == "" {
		return nil, trace, localFolderError(reply)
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
	data, err := r.receiveLocalFile(ctx, grant.Xfer, expected, slices.Contains(meta.Z, "zlib"), &trace)
	if ctx.Err() != nil {
		return nil, trace, ctx.Err()
	}
	if err != nil {
		return nil, trace, err
	}
	if !folderAllowed(r.control.ready(r.status())) {
		return nil, trace, errors.New("文件传输不可用")
	}
	r.recordFolderTransfer("get", expected, started)
	return data, trace, nil
}

func (r *Replay) receiveLocalFile(ctx context.Context, token string, size int64, compressed bool, trace *[]string) ([]byte, error) {
	client, closeLane := r.localFolderLane(context.WithValue(ctx, localDownload{}, true))
	defer closeLane()
	attach, err := proto.NewMsg("xfer.pc", 0, proto.XferAttach{Xfer: token, N: 0})
	if err != nil {
		return nil, err
	}
	*trace = append(*trace, attach.T)
	if err = proto.WriteMsg(client, attach); err != nil {
		return nil, err
	}
	// One lane requests all blocks in sequence, even if more were offered.
	data := make([]byte, 0, size)
	for i := range station.FolderBlocks(size) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		want := proto.ChunkHdr{I: i}
		if compressed {
			want.Z = "zlib"
		}
		*trace = append(*trace, "want")
		reply, err := localFolderExchange(ctx, client, "want", want, nil, "chunk")
		if err != nil {
			return nil, err
		}
		block, err := localDownloadChunk(client, reply, i, station.FolderChunk(size, i), compressed)
		if err != nil {
			return nil, err
		}
		data = append(data, block...)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	*trace = append(*trace, "sum")
	reply, err := localFolderExchange(ctx, client, "sum", struct{}{}, nil, "ok")
	if err != nil {
		return nil, err
	}
	var sum proto.SumReply
	if station.DecodeStrict(reply.Body, &sum) != nil || sum.Size != size || int64(len(data)) != size ||
		sum.Sha256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		return nil, errors.New("下载文件大小或校验不符")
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

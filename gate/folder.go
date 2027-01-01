package gate

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

func folderAllowed(s proto.PcStatus) bool { return s.Online && !s.Paused && len(s.Effective) > 0 }

// Private marker, not a wire option. In this adapter an upstream disconnect
// closes the data lane instead of impersonating a station rejection.
type localUpload struct{}

func (r *Replay) localUploadClosed(ctx context.Context) bool {
	if ctx.Value(localUpload{}) == nil || r.peer == nil || r.peer.sess == nil {
		return false
	}
	select {
	case <-r.peer.sess.Done():
		return true
	default:
		return false
	}
}

// No PC-supplied transfer ID is forwarded to the station.
func (r *Replay) forwardFolder(ctx context.Context, m proto.Msg) (proto.Msg, error) {
	if m.T != "put" && m.T != "get" {
		return r.peer.forwardContext(ctx, m)
	}
	fail := func(code, text string) (proto.Msg, error) {
		return proto.NewMsg("error", m.ID, proto.ErrorBody{Code: code, Msg: text})
	}
	token, err := transferID()
	if err != nil {
		return proto.Msg{}, err
	}
	registration := uploadRequest{folder: m.T}
	var out proto.Msg
	if m.T == "put" {
		var q proto.PutReq
		if station.DecodeStrict(m.Body, &q) != nil || q.Xfer != "" {
			return fail("badrequest", "请求看不懂")
		}
		q.Xfer = token
		registration.ID = q.Path
		registration.Size = q.Size
		out, err = proto.NewMsg(m.T, m.ID, q)
	} else {
		var q proto.GetReq
		if station.DecodeStrict(m.Body, &q) != nil || q.Xfer != "" {
			return fail("badrequest", "请求看不懂")
		}
		q.Xfer = token
		registration.ID = q.Path
		out, err = proto.NewMsg(m.T, m.ID, q)
	}
	if err != nil {
		return proto.Msg{}, err
	}
	resp, err := r.peer.forwardContext(ctx, out)
	if m.T == "get" && ctx.Err() != nil {
		// A sent get may have reserved a file before the reply arrived.
		// Only the gate's own token is eligible for cleanup.
		r.releaseFolder(token)
		return proto.Msg{}, ctx.Err()
	}
	if err != nil || resp.T != "reply" {
		return resp, err
	}
	var meta struct {
		Xfer         string
		Size         int64
		Chunk, Conns int
	}
	if resp.Decode(&meta) != nil || m.T == "get" && meta.Size > station.InlineBytes && meta.Xfer == "" {
		r.releaseFolder(token)
		return fail("badreply", "传输回复无效")
	}
	if meta.Xfer == "" {
		return resp, nil
	}
	if m.T == "get" {
		registration.Size = meta.Size
	}
	registration.lanes = meta.Conns
	if meta.Xfer != token || meta.Conns < 1 || meta.Conns > station.MaxConnections || meta.Chunk != station.ChunkSize || registration.Size <= station.InlineBytes {
		r.releaseFolder(token)
		return fail("badreply", "传输回复无效")
	}
	if _, err = r.transfers.track(token, registration, time.Now()); err != nil {
		r.releaseFolder(token)
		return fail("busy", err.Error())
	}
	return resp, nil
}

func (r *Replay) folderSlice(ctx context.Context, b station.FileSlice, v any) error {
	return r.folderSliceWithProgress(ctx, b, v, nil)
}
func (r *Replay) folderSliceWithProgress(ctx context.Context, b station.FileSlice, v any, progress func(int64) error) error {
	// An existing lane may outlive an authorization change. Recheck each
	// station frame, including one sent after a blocking PC payload read.
	// A release must still be allowed to dispose of staged data.
	if b.Op != "release" && !folderAllowed(r.control.ready(r.status())) {
		if r.localUploadClosed(ctx) {
			return ErrLocalStreamsBroken
		}
		return errors.New("文件传输不可用")
	}
	m, err := proto.NewMsg("fixture.folder", 0, b)
	if err != nil {
		return err
	}
	resp, err := r.peer.forwardWithProgress(ctx, m, progress)
	if err != nil {
		return err
	}
	if resp.T == "error" {
		var fail proto.ErrorBody
		if resp.Decode(&fail) == nil && fail.Msg != "" {
			return errors.New(fail.Msg)
		}
		return errors.New("算力站文件传输失败")
	}
	if resp.T != "reply" {
		return errors.New("传输回复无效")
	}
	if v != nil {
		return resp.Decode(v)
	}
	return nil
}

func (r *Replay) releaseFolder(token string) {
	ctx, done := context.WithTimeout(context.Background(), 3*time.Second)
	defer done()
	_ = r.folderSlice(ctx, station.FileSlice{Op: "release", Xfer: token}, nil)
}

func compressChunk(data []byte) []byte {
	var b bytes.Buffer
	z, _ := zlib.NewWriterLevel(&b, zlib.BestSpeed)
	_, _ = z.Write(data)
	_ = z.Close()
	if b.Len()*10 > len(data)*9 {
		return nil
	}
	return b.Bytes()
}

func (r *Replay) fetchBlock(ctx context.Context, token string, i, n int) ([]byte, error) {
	if n <= 0 || n > station.ChunkSize {
		return nil, errors.New("分块大小无效")
	}
	buf := make([]byte, 0, n)
	for len(buf) < n {
		part := station.FileSlice{Xfer: token, Op: "read", Index: i, Offset: int64(len(buf))}
		var reply station.FileSlice
		if err := r.folderSlice(ctx, part, &reply); err != nil {
			return nil, err
		}
		if len(reply.Data) != min(n-len(buf), station.FileFrame) {
			return nil, errors.New("分块长度不符")
		}
		buf = append(buf, reply.Data...)
	}
	return buf, nil
}
func (r *Replay) sendBlock(ctx context.Context, token string, i int, data []byte, digest string) error {
	for start := 0; start < len(data); start += station.FileFrame {
		end := min(start+station.FileFrame, len(data))
		part := station.FileSlice{Xfer: token, Op: "write", Index: i, Offset: int64(start), Data: data[start:end]}
		if end == len(data) {
			part.SHA256 = digest
		}
		if err := r.folderSlice(ctx, part, nil); err != nil {
			return err
		}
	}
	return nil
}

func (c *control) serveFolderTransfer(ctx context.Context, conn net.Conn, u *upload, token string, send func(proto.Msg, string, any) error) {
	r := c.replay
	for {
		if conn.SetDeadline(time.Now().Add(120*time.Second)) != nil {
			return
		}
		m, err := proto.ReadMsg(conn)
		if err != nil {
			return
		}
		refuse := func(s string) { _ = send(m, "error", proto.ErrorBody{Code: "xfer", Msg: s}) }
		if m.ID != 0 || !folderAllowed(c.ready(r.status())) {
			if r.localUploadClosed(ctx) {
				return
			}
			refuse("文件传输不可用")
			return
		}
		switch {
		case u.folder == "put" && m.T == "chunk":
			var h chunkHeader
			if station.DecodeStrict(m.Body, &h) != nil || h.Index == nil {
				refuse("分块序号无效")
				return
			}
			data, e := readChunk(conn, h, station.FolderChunk(u.Size, *h.Index))
			if e != nil {
				refuse("分块校验失败")
				return
			}
			if e = r.sendBlock(ctx, token, *h.Index, data, h.Hash); e != nil {
				if errors.Is(e, ErrLocalStreamsBroken) {
					return
				}
				refuse(e.Error())
				return
			}
			if send(m, "ok", map[string]int{"i": *h.Index}) != nil {
				return
			}
		case u.folder == "get" && m.T == "want":
			var h struct {
				I *int   `json:"i"`
				Z string `json:"z"`
			}
			if station.DecodeStrict(m.Body, &h) != nil || h.I == nil || h.Z != "" && h.Z != "zlib" {
				refuse("下载分块请求无效")
				return
			}
			data, e := r.fetchBlock(ctx, token, *h.I, station.FolderChunk(u.Size, *h.I))
			if e != nil {
				refuse(e.Error())
				return
			}
			head := proto.ChunkHdr{I: *h.I, Sha256: fmt.Sprintf("%x", sha256.Sum256(data))}
			if h.Z == "zlib" {
				if compressed := compressChunk(data); compressed != nil {
					data = compressed
					head.Z = "zlib"
					head.N = len(data)
				}
			}
			// A station read, hash and compression can all outlive the
			// grant. Check immediately before disclosing the block.
			if !folderAllowed(c.ready(r.status())) {
				refuse("文件传输不可用")
				return
			}
			if send(m, "chunk", head) != nil {
				return
			}
			if _, e = io.Copy(conn, bytes.NewReader(data)); e != nil {
				return
			}
		case u.folder == "get" && m.T == "sum" || u.folder == "put" && m.T == "commit":
			var body any = struct{}{}
			var answer any
			if m.T == "sum" {
				body = &proto.SumReply{}
				answer = body
			}
			var previous int64
			progress := func(n int64) error {
				if n < previous || n > u.Size {
					return errors.New("整文件校验进度超出范围")
				}
				if !folderAllowed(c.ready(r.status())) {
					return errors.New("文件传输不可用")
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := conn.SetDeadline(time.Now().Add(120 * time.Second)); err != nil {
					return err
				}
				previous = n
				return send(m, "progress", proto.Progress{Done: n})
			}
			if err = r.folderSliceWithProgress(ctx, station.FileSlice{Xfer: token, Op: m.T}, answer, progress); err != nil {
				if errors.Is(err, ErrLocalStreamsBroken) {
					return
				}
				refuse(err.Error())
				return
			}
			// A sum is permission to publish the partial file, even if
			// this attempt resumed with every block already present.
			if m.T == "sum" && !folderAllowed(c.ready(r.status())) {
				refuse("文件传输不可用")
				return
			}
			// A local download is complete only after the receiving end has
			// checked this reply against all bytes received on the pipe.
			if verified, ok := ctx.Value(localDownload{}).(chan proto.SumReply); ok && m.T == "sum" {
				select {
				case verified <- *body.(*proto.SumReply):
				default:
					refuse("重复校验")
					return
				}
			}
			// Only the assistant's local upload reports the full file on
			// commit. Ordinary PC traffic is recorded at last-lane exit.
			if m.T == "commit" && ctx.Value(localUpload{}) != nil {
				r.recordFolderTransfer(u.folder, u.Size, u.created)
			}
			_ = send(m, "ok", body)
			return
		default:
			refuse("传输操作无效")
			return
		}
	}
}

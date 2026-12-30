package gate

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"time"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// In the offline guest, the gate hosts the recovered desktop adapter directly.
const transferChunk = station.ChunkSize
const attachWait = 60 * time.Second

type uploadRequest struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Hash    string `json:"sha256"`
	Size    int64  `json:"size"`
	// These two fields are assigned only by the local gate, never by a PC frame.
	folder string
	lanes  int
}
type chunkHeader struct {
	Index *int   `json:"i"`
	Hash  string `json:"sha256"`
	Z     string `json:"z,omitempty"`
	N     int    `json:"n,omitempty"`
}
type upload struct {
	uploadRequest
	created time.Time
	joined  uint8
	batch   *station.ProjectUpload
}
type transfers struct {
	mu    sync.Mutex
	slots map[string]*upload
}

func (t *transfers) newXfer(q uploadRequest, now time.Time) (string, error) {
	id, err := transferID()
	if err != nil {
		return "", err
	}
	return t.track(id, q, now)
}
func transferID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
func (t *transfers) track(id string, q uploadRequest, now time.Time) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.slots == nil {
		t.slots = map[string]*upload{}
	}
	for id, u := range t.slots {
		if u.joined == 0 && now.Sub(u.created) > attachWait {
			delete(t.slots, id)
		}
	}
	if len(t.slots) >= station.MaxTransfers {
		return "", errors.New("同时在传的文件太多，等前面的传完再试")
	}
	for _, u := range t.slots {
		if u.uploadRequest == q {
			return "", errors.New("这个文件已在传输中")
		}
	}
	if t.slots[id] != nil {
		return "", errors.New("传输编号重复")
	}
	t.slots[id] = &upload{uploadRequest: q, created: now}
	return id, nil
}
func (t *transfers) attach(id string, index int, now time.Time) (*upload, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	u := t.slots[id]
	if u == nil {
		return nil, "expired"
	}
	if now.Sub(u.created) > attachWait {
		if u.joined == 0 {
			delete(t.slots, id)
		}
		return nil, "expired"
	}
	n := u.lanes
	if u.folder == "" {
		n = station.Connections(station.Blocks(u.Size))
	}
	if index < 0 || index >= n {
		return nil, "badrequest"
	}
	if u.joined&(1<<index) != 0 {
		return nil, "busy"
	}
	if u.folder == "" && u.batch == nil {
		batch, err := station.NewProjectUpload("", u.Size, u.Hash)
		if err != nil {
			delete(t.slots, id)
			return nil, "storage"
		}
		u.batch = batch
	}
	u.joined |= 1 << index
	return u, ""
}
func (t *transfers) endXfer(id string, index int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if u := t.slots[id]; u != nil && index >= 0 && index < station.MaxConnections && u.joined&(1<<index) != 0 {
		u.joined &^= 1 << index
		if u.joined == 0 {
			delete(t.slots, id)
			if u.batch != nil {
				_ = u.batch.Close()
			}
			return true
		}
	}
	return false
}
func (t *transfers) release(id, project string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, u := range t.slots {
		if u.Project == project && u.ID == id && u.joined == 0 {
			delete(t.slots, k)
		}
	}
}

func (r *Replay) syncOp(ctx context.Context, id uint64, q vmproto.ProjectSyncRequest) (proto.Msg, error) {
	req, err := proto.NewMsg("sync.project", id, q)
	if err != nil {
		return proto.Msg{}, err
	}
	return r.peer.forwardContext(ctx, req)
}
func (r *Replay) forwardXfer(ctx context.Context, m proto.Msg, st proto.PcStatus) (proto.Msg, error) {
	if r.control == nil {
		return proto.NewMsg("error", m.ID, proto.ErrorBody{Code: "disabled", Msg: "当前不允许项目同步"})
	}
	return r.registerProjectTransfer(ctx, m, st)
}

// The control service and an explicit in-process transfer have different
// admission checks. Both must obtain the same want receipt before reserving
// a token for the requested digest, project and transaction.
func (r *Replay) registerProjectTransfer(ctx context.Context, m proto.Msg, st proto.PcStatus) (proto.Msg, error) {
	fail := func(code, text string) (proto.Msg, error) {
		return proto.NewMsg("error", m.ID, proto.ErrorBody{Code: code, Msg: text})
	}
	if r.peer == nil || !st.VMSyncSupported || !slices.Contains(st.Effective, "native") {
		return fail("disabled", "当前不允许项目同步")
	}
	var q uploadRequest
	if m.Decode(&q) != nil || q.Size <= vmproto.MaxSyncInline || q.Size > vmproto.MaxSyncFile {
		return fail("badrequest", "请求看不懂")
	}
	want := vmproto.ProjectSyncRequest{Op: "want", Project: q.Project, ID: q.ID, Hash: q.Hash}
	if want.Validate() != nil {
		return fail("badrequest", "请求看不懂")
	}
	reply, err := r.syncOp(ctx, m.ID, want)
	if err != nil || reply.T == "error" {
		return reply, err
	}
	var result vmproto.ProjectSyncResult
	if reply.T != "reply" || reply.Decode(&result) != nil || result.Size != q.Size {
		return fail("sync", "内容长度不符合清单")
	}
	token, err := r.transfers.newXfer(q, time.Now())
	if err != nil {
		return fail("busy", err.Error())
	}
	return proto.NewMsg("reply", m.ID, map[string]any{"xfer": token, "conns": station.Connections(station.Blocks(q.Size)), "chunk": transferChunk, "z": []string{"zlib"}})
}

func readChunk(r io.Reader, h chunkHeader, size int) ([]byte, error) {
	bad := errors.New("文件分块长度、编码或校验值不符")
	if size < 1 || size > transferChunk || len(h.Hash) != 64 {
		return nil, bad
	}
	n := size
	if h.Z == "zlib" {
		if h.N < 1 || h.N > size {
			return nil, bad
		}
		n = h.N
	} else if h.Z != "" || h.N != 0 {
		return nil, bad
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	if h.Z == "zlib" {
		input := bytes.NewReader(b)
		decoder, err := zlib.NewReader(input)
		if err != nil {
			return nil, bad
		}
		decoded, err := io.ReadAll(io.LimitReader(decoder, int64(size)+1))
		if e := decoder.Close(); e != nil || err != nil || len(decoded) != size || input.Len() != 0 {
			return nil, bad
		}
		b = decoded
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != h.Hash {
		return nil, bad
	}
	return b, nil
}

func (c *control) serveXfer(ctx context.Context, conn net.Conn, m proto.Msg) {
	r := c.replay
	send := func(req proto.Msg, kind string, body any) error {
		answer, err := proto.NewMsg(kind, req.ID, body)
		if err != nil {
			return err
		}
		if c.emit != nil {
			event := summarize(req, answer)
			if req.T == "chunk" {
				var meta chunkHeader
				if req.Decode(&meta) == nil && meta.Z == "zlib" {
					event.Op = "zlib"
				} else {
					event.Op = "raw"
				}
			}
			c.emit(event)
		}
		return proto.WriteMsg(conn, answer)
	}
	reject := func(req proto.Msg, why string) { _ = send(req, "error", proto.ErrorBody{Code: "sync", Msg: why}) }
	var attach proto.XferAttach
	if m.ID != 0 || m.Decode(&attach) != nil || r.peer == nil {
		_ = send(m, "error", proto.ErrorBody{Code: "badrequest", Msg: "请求看不懂"})
		return
	}
	start := time.Now()
	q, code := r.transfers.attach(attach.Xfer, attach.N, start)
	if code != "" {
		text := "这次传输已经过期了，请重新同步"
		if code == "busy" {
			text = "这条传输连接已经有人用了"
		} else if code == "badrequest" {
			text = "传输连接序号无效"
		} else if code == "storage" {
			text = "无法暂存项目文件"
		}
		_ = send(m, "error", proto.ErrorBody{Code: code, Msg: text})
		return
	}
	defer func() {
		if r.transfers.endXfer(attach.Xfer, attach.N) && q.folder != "" {
			r.releaseFolder(attach.Xfer)
		}
	}()
	if c.emit != nil {
		c.emit(Traffic{Request: "xfer.pc", Response: "attached", Lane: &attach.N, Op: q.folder})
	}
	if q.folder != "" {
		c.serveFolderTransfer(ctx, conn, q, attach.Xfer, send)
		return
	}
	for {
		if conn.SetDeadline(time.Now().Add(5*time.Minute)) != nil {
			return
		}
		req, err := proto.ReadMsg(conn)
		if err != nil {
			return
		}
		st := c.ready(r.status())
		if req.ID != 0 || !st.VMSyncSupported || !slices.Contains(st.Effective, "native") {
			reject(req, "同步不可用")
			return
		}
		switch req.T {
		case "chunk":
			var h chunkHeader
			if req.Decode(&h) != nil || h.Index == nil || station.ChunkLength(q.Size, *h.Index) == 0 {
				reject(req, "分块序号无效")
				return
			}
			data, err := readChunk(conn, h, station.ChunkLength(q.Size, *h.Index))
			if err != nil {
				reject(req, err.Error())
				return
			}
			st = c.ready(r.status())
			if !st.VMSyncSupported || !slices.Contains(st.Effective, "native") {
				reject(req, "同步不可用")
				return
			}
			if err = q.batch.Put(*h.Index, data); err != nil {
				reject(req, "分块无法写入")
				return
			}
			if send(req, "ok", map[string]int{"i": *h.Index}) != nil {
				return
			}
		case "commit":
			var body proto.ErrorBody
			err = q.batch.Deliver(func(off int64, data []byte, final bool) error {
				st := c.ready(r.status())
				if !st.VMSyncSupported || !slices.Contains(st.Effective, "native") {
					return errors.New("同步不可用")
				}
				blob := vmproto.ProjectSyncRequest{Op: "blob", Project: q.Project, ID: q.ID, Hash: q.Hash, Offset: off, Data: data, Final: final}
				resp, err := r.syncOp(ctx, req.ID, blob)
				if err != nil {
					return err
				}
				if c.emit != nil {
					c.emit(Traffic{Request: "sync.project", Response: resp.T, Op: "xfer.blob", Offset: &off, Bytes: len(data), Final: final})
				}
				if resp.T != "reply" {
					if resp.T == "error" {
						_ = resp.Decode(&body)
					}
					return errors.New("分块未提交")
				}
				return nil
			})
			if err != nil {
				if body.Code != "" {
					_ = send(req, "error", body)
				} else {
					reject(req, "项目文件不完整、校验失败或无法提交")
				}
				return
			}
			stat := proto.XferStat{Kind: "sync.put", Bytes: q.Size, Ms: max(1, time.Since(q.created).Milliseconds()), At: time.Now().UTC().Format(time.RFC3339)}
			r.peer.mu.Lock()
			r.peer.lastXfer = &stat
			r.peer.mu.Unlock()
			_ = send(req, "ok", struct{}{})
			return
		default:
			reject(req, "传输操作无效")
			return
		}
	}
}

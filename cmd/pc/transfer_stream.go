package main

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

const (
	transferIdle      = 120 * time.Second
	compressionSample = 64 << 10
	// Same resume-table ceiling as the disk-backed station, independent
	// of a peer which might announce very small chunks.
	maxTransferBlocks = (65536 << 30) / station.ChunkSize
)

type blockPlan struct {
	size         int64
	chunk, count int
	compress     bool
}

func makeBlockPlan(size int64, chunk int, codecs []string) (blockPlan, error) {
	if size <= 0 || size > pcMaxFile || chunk <= 0 || chunk > station.ChunkSize {
		return blockPlan{}, errors.New("分块大小无效")
	}
	count := 1 + (size-1)/int64(chunk)
	if count > maxTransferBlocks {
		return blockPlan{}, errors.New("分块记录超出上限")
	}
	return blockPlan{size: size, chunk: chunk, count: int(count), compress: slices.Contains(codecs, "zlib")}, nil
}
func (p blockPlan) length(i int) int {
	if i < 0 || i >= p.count {
		return 0
	}
	return int(min(int64(p.chunk), p.size-int64(i)*int64(p.chunk)))
}
func (p blockPlan) offset(i int) int64 { return int64(i) * int64(p.chunk) }

func tryZlib(data []byte) []byte {
	pack := func(b []byte) []byte {
		var buf bytes.Buffer
		wr, _ := zlib.NewWriterLevel(&buf, zlib.BestSpeed)
		if _, err := wr.Write(b); err != nil {
			return nil
		}
		if wr.Close() != nil || buf.Len()*10 > len(b)*9 {
			return nil
		}
		return buf.Bytes()
	}
	if len(data) > compressionSample && pack(data[:compressionSample]) == nil {
		return nil
	}
	return pack(data)
}

func decodeChunkData(conn net.Conn, head proto.ChunkHdr, expected int) ([]byte, error) {
	if head.I < 0 || len(head.Sha256) != sha256.Size*2 || expected <= 0 || expected > station.ChunkSize {
		return nil, errors.New("下载分块回复无效")
	}
	n := expected
	if head.Z == "zlib" {
		if head.N < 1 || head.N > expected {
			return nil, errors.New("下载压缩分块无效")
		}
		n = head.N
	} else if head.Z != "" || head.N != 0 {
		return nil, errors.New("下载分块编码无效")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(conn, data); err != nil {
		return nil, err
	}
	if head.Z == "zlib" {
		src := bytes.NewReader(data)
		zr, err := zlib.NewReader(src)
		if err != nil {
			return nil, errors.New("压缩块头无效")
		}
		b, err := io.ReadAll(io.LimitReader(zr, int64(expected)+1))
		endErr := zr.Close()
		if err != nil || endErr != nil || len(b) != expected || src.Len() != 0 {
			return nil, errors.New("压缩块长度、校验或结尾无效")
		}
		data = b
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != head.Sha256 {
		return nil, errors.New("下载分块校验失败")
	}
	return data, nil
}

// A frame can be preceded by progress messages while the station hashes a
// large file. Refresh only the inactivity timeout, not the logical operation.
// Repeated counters are valid when the gate has verified the full file
// and is still waiting for the VM to acknowledge the remaining blobs.
func receiveTransfer(conn net.Conn, want string, out any, total int64, progress func(int64)) error {
	var previous int64
	for {
		if err := conn.SetReadDeadline(time.Now().Add(transferIdle)); err != nil {
			return err
		}
		m, err := proto.ReadMsg(conn)
		if err != nil {
			return err
		}
		if m.ID != 0 {
			return errors.New("传输回复编号无效")
		}
		if m.T == "progress" {
			var v struct {
				Done *int64 `json:"done"`
			}
			if _, ok := exactPCFields(m.Body, "done"); !ok || m.Decode(&v) != nil || v.Done == nil || *v.Done < previous || *v.Done > total {
				return errors.New("传输进度无效")
			}
			previous = *v.Done
			if progress != nil {
				progress(previous)
			}
			continue
		}
		if m.T == "error" {
			var body proto.ErrorBody
			if m.Decode(&body) == nil {
				return &remoteError{Code: body.Code, Msg: body.Msg}
			}
			return errors.New("传输错误回执无效")
		}
		if m.T != want {
			return errors.New("传输回复无效")
		}
		if out != nil && station.DecodeStrict(m.Body, out) != nil {
			return errors.New("传输回复格式无效")
		}
		return nil
	}
}

func (p blockPlan) upload(conn net.Conn, f *os.File, i int) (int, error) {
	return p.uploadChecked(conn, f, i, nil)
}

// Sync checks its manifest before writing even the block header.
func (p blockPlan) uploadChecked(conn net.Conn, f *os.File, i int, want *[sha256.Size]byte) (int, error) {
	size := p.length(i)
	if size <= 0 {
		return 0, errors.New("分块序号无效")
	}
	data := make([]byte, size)
	n, err := f.ReadAt(data, p.offset(i))
	if err != nil || n != size {
		return 0, errors.New("本地文件在传输期间发生变化")
	}
	hash := sha256.Sum256(data)
	if want != nil && hash != *want {
		return 0, errors.New("本地文件在传输期间发生变化")
	}
	head := proto.ChunkHdr{I: i, Sha256: hex.EncodeToString(hash[:])}
	if p.compress {
		if compressed := tryZlib(data); compressed != nil {
			data = compressed
			head.Z = "zlib"
			head.N = len(data)
		}
	}
	if err := transferFrame(conn, "chunk", head); err != nil {
		return 0, err
	}
	if err := writeAll(conn, data); err != nil {
		return 0, err
	}
	var ack struct {
		I *int `json:"i"`
	}
	if err := receiveTransfer(conn, "ok", &ack, p.size, nil); err != nil {
		return 0, err
	}
	if ack.I == nil || *ack.I != i {
		return 0, errors.New("分块回执序号不一致")
	}
	return len(data), nil
}

func (p blockPlan) download(conn net.Conn, i int) ([]byte, int, error) {
	want := struct {
		I int    `json:"i"`
		Z string `json:"z,omitempty"`
	}{I: i}
	if p.compress {
		want.Z = "zlib"
	}
	if err := transferFrame(conn, "want", want); err != nil {
		return nil, 0, err
	}
	var h struct {
		I      *int   `json:"i"`
		Sha256 string `json:"sha256"`
		Z      string `json:"z"`
		N      *int   `json:"n"`
	}
	if err := receiveTransfer(conn, "chunk", &h, p.size, nil); err != nil {
		return nil, 0, err
	}
	if h.I == nil || *h.I != i || h.Z != "" && (!p.compress || h.Z != "zlib") || (h.N != nil) != (h.Z != "") {
		return nil, 0, errors.New("下载分块序号或编码无效")
	}
	head := proto.ChunkHdr{I: i, Sha256: h.Sha256, Z: h.Z}
	wire := p.length(i)
	if h.N != nil {
		head.N = *h.N
		wire = *h.N
	}
	data, err := decodeChunkData(conn, head, p.length(i))
	return data, wire, err
}

func lostDataLane(err error) bool {
	var op *net.OpError
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) || errors.Is(err, os.ErrDeadlineExceeded) || errors.As(err, &op)
}

// If the station has already opened a file and local setup then fails,
// attach and close a single idle lane. The last lane's close releases the
// lease. Never choose an alternative route or send commit, sum or data.
func (c *client) abandonTransfer(token string, lanes int) {
	if c == nil || token == "" || len(token) > 256 || lanes < 1 || lanes > station.MaxConnections {
		return
	}
	var conn net.Conn
	if c.openLane != nil {
		conn, _ = c.openLane(token, 0)
	} else if c.route != "" {
		conn, _ = openTransferAt(c.route, token, 0)
	}
	if conn != nil {
		_ = conn.Close()
	}
}

// Keep all connections pinned to the control socket selected at command
// start. A failed byte stream may lose a block, never retry commit or sum.
func (c *client) fileStreams(token string, count int, missing []int, work func(net.Conn, int) error, finish func(net.Conn) error) error {
	if c == nil || token == "" || count < 1 || count > station.MaxConnections {
		return errors.New("传输连接登记无效")
	}
	// A later local read cannot turn an unconfirmed data receipt into a
	// reason to reconnect. Restore the idle start only on a confirmed finish.
	control, _ := c.conn.(*transferControl)
	var idleSince time.Time
	if control != nil {
		idleSince, control.idleSince = control.idleSince, time.Time{}
	}
	path := c.route
	if path == "" {
		path = socketPath()
	}
	open := c.openLane
	if open == nil {
		open = func(token string, n int) (net.Conn, error) { return openTransferAt(path, token, n) }
	}
	lanes := make([]net.Conn, count)
	defer closeTransferLanes(lanes)
	var firstErr error
	for i := range lanes {
		conn, err := open(token, i)
		if err != nil {
			if conn != nil {
				conn.Close()
			}
			if !lostDataLane(err) {
				return err
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if conn == nil {
			return errors.New("传输连接为空")
		}
		lanes[i] = conn
	}
	// Each lane can fail only once. Failed blocks go to the end of the
	// queue and are retried only on surviving lanes, with no new dial.
	var mu sync.Mutex
	var fatal error
	var wg sync.WaitGroup
	active := 0
	for _, l := range lanes {
		if l != nil {
			active++
		}
	}
	if active == 0 {
		return fmt.Errorf("本地算力站不在线，传输连接不可用（%w）", firstErr)
	}
	// Wait for in-flight blocks even after the queue empties. Losing the
	// last reply can otherwise strand work when all other lanes returned.
	todo := slices.Clone(missing)
	cond := sync.NewCond(&mu)
	inflight := 0
	for i, l := range lanes {
		if l == nil {
			continue
		}
		wg.Go(func() {
			for {
				mu.Lock()
				for len(todo) == 0 && inflight > 0 && fatal == nil {
					cond.Wait()
				}
				if len(todo) == 0 || fatal != nil {
					mu.Unlock()
					return
				}
				index := todo[0]
				todo = todo[1:]
				inflight++
				mu.Unlock()
				err := work(l, index)
				mu.Lock()
				inflight--
				if err == nil {
					if inflight == 0 {
						cond.Broadcast()
					}
					mu.Unlock()
					continue
				}
				if fatal == nil {
					if lostDataLane(err) {
						lanes[i] = nil
						l.Close()
						todo = append(todo, index)
					} else {
						fatal = err
						closeTransferLanes(lanes)
					}
				}
				cond.Broadcast()
				mu.Unlock()
				return
			}
		})
	}
	wg.Wait()
	if fatal != nil {
		return fatal
	}
	broken := errors.New("传输连接断了，再运行一次同样的命令会接着传")
	if len(todo) > 0 {
		return broken
	}
	for _, lane := range lanes {
		if lane != nil {
			if err := finish(lane); err != nil {
				if lostDataLane(err) {
					return fmt.Errorf("本地算力站不在线，最终回执未确认（%w）", err)
				}
				return err
			}
			if control != nil {
				control.idleSince, control.readyFor = idleSince, afterDataLane
			}
			return nil
		}
	}
	return broken
}

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"wscompute/proto"
	"wscompute/station"
)

// The PC protocol keeps small files in the registration frame. Larger files
// use independent xfer.pc lanes and the same chunk/want/sum frames used by
// the station and gate. The station still validates the negotiated lane count
// and every block digest.
const pcMaxFile = station.MaxVMFileBytes

type transferOptions struct {
	force bool
	args  []string
}

func parseTransferOptions(args []string) (transferOptions, error) {
	var out transferOptions
	for _, arg := range args {
		switch arg {
		case "-f", "--force":
			out.force = true
		default:
			if strings.HasPrefix(arg, "-") {
				return out, errors.New("文件传输参数无效")
			}
			out.args = append(out.args, arg)
		}
	}
	return out, nil
}

func localFilePath(raw string) (string, error) {
	if raw == "" || raw == "-" {
		return "", errors.New("本地文件路径无效")
	}
	p := filepath.Clean(raw)
	if p == "." || p == string(filepath.Separator) {
		return "", errors.New("本地文件路径无效")
	}
	return p, nil
}

func digestFile(path string, size int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() || before.Size() != size {
		return "", errors.New("本地文件在读取期间发生变化")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, size+1))
	if err != nil {
		return "", err
	}
	after, statErr := f.Stat()
	if n != size || statErr != nil || !after.Mode().IsRegular() || after.Size() != size {
		return "", errors.New("本地文件在读取期间发生变化")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if n > 0 {
			b = b[n:]
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func transferFrame(conn net.Conn, kind string, body any) error {
	m, err := proto.NewMsg(kind, 0, body)
	if err != nil {
		return err
	}
	return proto.WriteMsg(conn, m)
}

func readTransferReply(conn net.Conn, want string, out any) error {
	m, err := proto.ReadMsg(conn)
	if err != nil {
		return err
	}
	if m.T == "error" {
		var body proto.ErrorBody
		if m.Decode(&body) == nil {
			return &remoteError{Code: body.Code, Msg: body.Msg}
		}
		return errors.New("传输回复无效")
	}
	if m.T != want || m.ID != 0 {
		return errors.New("传输回复无效")
	}
	if out != nil && station.DecodeStrict(m.Body, out) != nil {
		return errors.New("传输回复格式无效")
	}
	return nil
}

func openTransfer(token string, lane int) (net.Conn, error) {
	if token == "" {
		return nil, errors.New("传输编号为空")
	}
	if lane < 0 || lane >= station.MaxConnections {
		return nil, errors.New("传输连接序号无效")
	}
	conn, err := connect(socketPath())
	if err != nil {
		return nil, err
	}
	if err = transferFrame(conn.conn, "xfer.pc", proto.XferAttach{Xfer: token, N: lane}); err != nil {
		conn.close()
		return nil, err
	}
	return conn.conn, nil
}

func openTransferLanes(token string, count int) ([]net.Conn, error) {
	if count < 1 || count > station.MaxConnections {
		return nil, errors.New("传输连接数无效")
	}
	lanes := make([]net.Conn, 0, count)
	for lane := 0; lane < count; lane++ {
		conn, err := openTransfer(token, lane)
		if err != nil {
			closeTransferLanes(lanes)
			return nil, err
		}
		lanes = append(lanes, conn)
	}
	return lanes, nil
}

func closeTransferLanes(lanes []net.Conn) {
	for _, conn := range lanes {
		if conn != nil {
			_ = conn.Close()
		}
	}
}

// parallelBlocks distributes each block once. A failed worker closes the
// shared stop signal, allowing the other workers to leave without scheduling
// additional blocks. stopFn is called once on failure so blocking network
// workers can be released before the scheduler waits for them.
func parallelBlocks(conns int, blocks []int, stopFn func(), fn func(int, int) error) error {
	if conns < 1 || conns > station.MaxConnections || fn == nil {
		return errors.New("分块并行参数无效")
	}
	if len(blocks) == 0 {
		return nil
	}
	workers := min(conns, len(blocks))
	stop := make(chan struct{})
	var stopOnce sync.Once
	var mu sync.Mutex
	next := 0
	var firstErr error
	nextBlock := func() (int, bool) {
		mu.Lock()
		defer mu.Unlock()
		if next >= len(blocks) {
			return 0, false
		}
		block := blocks[next]
		next++
		return block, true
	}
	report := func(err error) {
		if err == nil {
			return
		}
		stopOnce.Do(func() {
			mu.Lock()
			firstErr = err
			mu.Unlock()
			if stopFn != nil {
				stopFn()
			}
			close(stop)
		})
	}
	var wg sync.WaitGroup
	for lane := 0; lane < workers; lane++ {
		lane := lane
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				block, ok := nextBlock()
				if !ok {
					return
				}
				if err := fn(lane, block); err != nil {
					report(err)
					return
				}
			}
		})
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	return firstErr
}

func missingBlocks(size int64, have [][2]int) ([]int, error) {
	count := station.FolderBlocks(size)
	if count == 0 {
		return nil, errors.New("文件长度无效")
	}
	done := make([]bool, count)
	if err := station.ExpandRanges(have, done); err != nil {
		return nil, errors.New("分块记录无效")
	}
	out := make([]int, 0, count)
	for i, ok := range done {
		if !ok {
			out = append(out, i)
		}
	}
	return out, nil
}

func sendUploadChunk(conn net.Conn, f *os.File, size int64, index int) error {
	length := station.FolderChunk(size, index)
	if length <= 0 {
		return errors.New("分块序号无效")
	}
	data := make([]byte, length)
	n, err := f.ReadAt(data, int64(index)*station.ChunkSize)
	if err != nil || n != len(data) {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return err
	}
	h := sha256.Sum256(data)
	if err := transferFrame(conn, "chunk", proto.ChunkHdr{I: index, Sha256: hex.EncodeToString(h[:])}); err != nil {
		return err
	}
	if err := writeAll(conn, data); err != nil {
		return err
	}
	var ack struct {
		I *int `json:"i"`
	}
	if err := readTransferReply(conn, "ok", &ack); err != nil {
		return err
	}
	if ack.I == nil || *ack.I != index {
		return errors.New("分块回执序号不一致")
	}
	return nil
}

func uploadLarge(c *client, remote, local string, size int64, sum string, force bool) error {
	put := proto.PutReq{Path: remote, Size: size, Sha256: sum, Force: force}
	var reply proto.PutReply
	if err := c.call("put", put, &reply); err != nil {
		return err
	}
	if reply.Done || reply.Same {
		return nil
	}
	if reply.Xfer == "" || reply.Chunk != station.ChunkSize || reply.Conns < 1 || reply.Conns > station.MaxConnections {
		return errors.New("上传分块登记无效")
	}
	missing, err := missingBlocks(size, reply.Have)
	if err != nil {
		return err
	}
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	lanes, err := openTransferLanes(reply.Xfer, reply.Conns)
	if err != nil {
		return err
	}
	defer closeTransferLanes(lanes)
	if err := parallelBlocks(len(lanes), missing, func() { closeTransferLanes(lanes) }, func(lane, index int) error {
		// The scheduler assigns each block to exactly one lane. ReadAt is safe
		// for concurrent readers and keeps the local file offset independent.
		return sendUploadChunk(lanes[lane], f, size, index)
	}); err != nil {
		closeTransferLanes(lanes)
		return err
	}
	if err := transferFrame(lanes[0], "commit", struct{}{}); err != nil {
		return err
	}
	return readTransferReply(lanes[0], "ok", &struct{}{})
}

func newAtomicOutput(path string, force bool) (*os.File, string, error) {
	path, err := localFilePath(path)
	if err != nil {
		return nil, "", err
	}
	if info, e := os.Lstat(path); e == nil {
		if !force {
			return nil, "", errors.New("本地目标已存在，请加 --force")
		}
		if !info.Mode().IsRegular() {
			return nil, "", errors.New("本地目标不是普通文件")
		}
	} else if !os.IsNotExist(e) {
		return nil, "", e
	}
	dir := filepath.Dir(path)
	name := filepath.Base(path)
	f, err := os.CreateTemp(dir, "."+name+".pc-*")
	if err != nil {
		return nil, "", err
	}
	if err = f.Chmod(0600); err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, "", err
	}
	return f, path, nil
}

func finishAtomicOutput(f *os.File, path string, force bool) error {
	tmp := f.Name()
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if force {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func decodeChunkData(conn net.Conn, head proto.ChunkHdr, expected int) ([]byte, error) {
	if head.I < 0 || head.Sha256 == "" || expected <= 0 {
		return nil, errors.New("下载分块回复无效")
	}
	n := expected
	if head.Z == "zlib" {
		if head.N <= 0 || head.N > expected*2+1024 {
			return nil, errors.New("下载压缩分块无效")
		}
		n = head.N
	} else if head.Z != "" || head.N != 0 {
		return nil, errors.New("下载分块编码无效")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(conn, b); err != nil {
		return nil, err
	}
	if head.Z == "zlib" {
		return nil, errors.New("CLI 不接受压缩下载分块")
	}
	if len(b) != expected {
		return nil, errors.New("下载分块长度不符")
	}
	h := sha256.Sum256(b)
	if hex.EncodeToString(h[:]) != head.Sha256 {
		return nil, errors.New("下载分块校验失败")
	}
	return b, nil
}

func downloadLarge(c *client, remote, local string, meta proto.GetReply, force bool) error {
	if meta.Size <= station.InlineBytes || meta.Xfer == "" || meta.Chunk != station.ChunkSize || meta.Conns < 1 || meta.Conns > station.MaxConnections {
		return errors.New("下载分块登记无效")
	}
	out, path, err := newAtomicOutput(local, force)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			out.Close()
			os.Remove(out.Name())
		}
	}()
	lanes, err := openTransferLanes(meta.Xfer, meta.Conns)
	if err != nil {
		return err
	}
	defer closeTransferLanes(lanes)
	blocks := station.FolderBlocks(meta.Size)
	indices := make([]int, blocks)
	for i := range indices {
		indices[i] = i
	}
	if err := parallelBlocks(len(lanes), indices, func() { closeTransferLanes(lanes) }, func(lane, i int) error {
		conn := lanes[lane]
		if err := transferFrame(conn, "want", proto.ChunkHdr{I: i}); err != nil {
			return err
		}
		m, err := proto.ReadMsg(conn)
		if err != nil {
			return err
		}
		if m.T == "error" {
			var body proto.ErrorBody
			if m.Decode(&body) == nil {
				return &remoteError{Code: body.Code, Msg: body.Msg}
			}
			return errors.New("下载分块回复无效")
		}
		if m.T != "chunk" || m.ID != 0 {
			return errors.New("下载分块回复无效")
		}
		var head proto.ChunkHdr
		if station.DecodeStrict(m.Body, &head) != nil || head.I != i {
			return errors.New("下载分块序号无效")
		}
		block, err := decodeChunkData(conn, head, station.FolderChunk(meta.Size, i))
		if err != nil {
			return err
		}
		_, err = out.WriteAt(block, int64(i)*station.ChunkSize)
		return err
	}); err != nil {
		closeTransferLanes(lanes)
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, io.NewSectionReader(out, 0, meta.Size)); err != nil {
		return err
	}
	if err := transferFrame(lanes[0], "sum", struct{}{}); err != nil {
		return err
	}
	var sum proto.SumReply
	if err := readTransferReply(lanes[0], "ok", &sum); err != nil {
		return err
	}
	want := hex.EncodeToString(hash.Sum(nil))
	if sum.Size != meta.Size || sum.Sha256 != want || meta.Sha256 != "" && meta.Sha256 != want {
		return errors.New("下载文件大小或校验不符")
	}
	if err := finishAtomicOutput(out, path, force); err != nil {
		return err
	}
	committed = true
	return nil
}

func runPut(c *client, args []string, jsonOut bool) error {
	opts, err := parseTransferOptions(args)
	if err != nil || len(opts.args) != 2 {
		return errors.New("用法：pc put [--force] 本地文件 算力站路径")
	}
	local, err := localFilePath(opts.args[0])
	if err != nil {
		return err
	}
	remote, err := folderPath(opts.args[1])
	if err != nil || remote == "" || strings.HasSuffix(opts.args[1], "/") {
		return errors.New("算力站文件路径无效")
	}
	info, err := os.Stat(local)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > pcMaxFile {
		return errors.New("本地文件长度或类型无效")
	}
	sum, err := digestFile(local, info.Size())
	if err != nil {
		return err
	}
	if info.Size() <= station.InlineBytes {
		data, e := os.ReadFile(local)
		if e != nil {
			return e
		}
		var reply proto.PutReply
		if err = c.call("put", proto.PutReq{Path: remote, Size: info.Size(), Sha256: sum, Force: opts.force, Data: data}, &reply); err != nil {
			return err
		}
		if !reply.Done && !reply.Same {
			return errors.New("上传回执无效")
		}
	} else if err = uploadLarge(c, remote, local, info.Size(), sum, opts.force); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(map[string]any{"path": remote, "size": info.Size(), "sha256": sum, "uploaded": true})
	}
	_, err = fmt.Fprintf(os.Stdout, "已上传 %s\n", remote)
	return err
}

func runGet(c *client, args []string, jsonOut bool) error {
	opts, err := parseTransferOptions(args)
	if err != nil || len(opts.args) < 1 || len(opts.args) > 2 {
		return errors.New("用法：pc get [--force] 算力站路径 [本地文件]")
	}
	remote, err := folderPath(opts.args[0])
	if err != nil || remote == "" || strings.HasSuffix(opts.args[0], "/") {
		return errors.New("算力站文件路径无效")
	}
	local := filepath.Base(filepath.FromSlash(remote))
	if len(opts.args) == 2 {
		local = opts.args[1]
	}
	local, err = localFilePath(local)
	if err != nil {
		return err
	}
	var meta proto.GetReply
	if err = c.call("get", proto.GetReq{Path: remote, Max: pcMaxFile}, &meta); err != nil {
		return err
	}
	if meta.Size < 0 || meta.Size > pcMaxFile {
		return errors.New("下载文件长度无效")
	}
	if meta.Size <= station.InlineBytes {
		if int64(len(meta.Data)) != meta.Size || meta.Sha256 == "" {
			return errors.New("下载回执无效")
		}
		sum := sha256.Sum256(meta.Data)
		got := hex.EncodeToString(sum[:])
		if got != meta.Sha256 {
			return errors.New("下载文件校验失败")
		}
		out, path, e := newAtomicOutput(local, opts.force)
		if e != nil {
			return e
		}
		if _, e = out.Write(meta.Data); e == nil {
			e = finishAtomicOutput(out, path, opts.force)
		}
		if e != nil {
			out.Close()
			os.Remove(out.Name())
			return e
		}
		if jsonOut {
			return printJSON(map[string]any{"path": local, "size": meta.Size, "sha256": got, "downloaded": true})
		}
		_, e = fmt.Fprintf(os.Stdout, "已下载 %s\n", local)
		return e
	}
	if err = downloadLarge(c, remote, local, meta, opts.force); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(map[string]any{"path": local, "size": meta.Size, "sha256": meta.Sha256, "downloaded": true})
	}
	_, err = fmt.Fprintf(os.Stdout, "已下载 %s\n", local)
	return err
}

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"wscompute/proto"
	"wscompute/station"
)

// The PC protocol keeps small files in the registration frame. Larger files
// use independent xfer.pc lanes and the same chunk/want/sum frames used by
// the station and gate. The station still validates the negotiated lane count
// and every block digest.
// The shared folder and vm.files.* have separate limits. The station's
// shared folder bounds the resume bitmap at 65536 GiB, the VM copy path at 8 GiB.
const pcMaxFile = int64(65536 << 30)

type transferOptions struct {
	force, recursive, yes bool
	args                  []string
}

func parseTransferOptions(args []string) (transferOptions, error) {
	return parseFileOptions(args, false)
}

func parseFileOptions(args []string, removal bool) (transferOptions, error) {
	var out transferOptions
	paths := false
	for _, a := range args {
		if paths || !strings.HasPrefix(a, "-") || a == "-" {
			out.args = append(out.args, a)
			continue
		}
		switch a {
		case "--":
			paths = true
		case "--force":
			out.force = true
		case "--recursive":
			out.recursive = true
		case "--yes":
			out.yes = true
		default:
			for _, flag := range a[1:] {
				switch flag {
				case 'f':
					out.force = true
				case 'r', 'R':
					if flag == 'R' && !removal {
						return out, errors.New("文件传输参数无效")
					}
					out.recursive = true
				case 'y':
					out.yes = true
				default:
					return out, errors.New("文件传输参数无效")
				}
			}
		}
	}
	return out, nil
}

func localFilePath(raw string) (string, error) {
	if raw == "" || strings.IndexByte(raw, 0) >= 0 {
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
	if err := conn.SetDeadline(time.Now().Add(transferIdle)); err != nil {
		return err
	}
	m, err := proto.NewMsg(kind, 0, body)
	if err != nil {
		return err
	}
	return proto.WriteMsg(conn, m)
}

func readTransferReply(conn net.Conn, want string, out any) error {
	return receiveTransfer(conn, want, out, nil)
}

func openTransfer(token string, lane int) (net.Conn, error) {
	return openTransferAt(socketPath(), token, lane)
}

func openTransferAt(route, token string, lane int) (net.Conn, error) {
	if token == "" {
		return nil, errors.New("传输编号为空")
	}
	if lane < 0 || lane >= station.MaxConnections {
		return nil, errors.New("传输连接序号无效")
	}
	conn, err := connect(route)
	if err != nil {
		return nil, err
	}
	if err = transferFrame(conn.conn, "xfer.pc", proto.XferAttach{Xfer: token, N: lane}); err != nil {
		conn.close()
		return nil, err
	}
	return conn.conn, nil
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
	p, err := makeBlockPlan(size, station.ChunkSize, nil)
	if err != nil {
		return err
	}
	_, err = p.upload(conn, f, index)
	return err
}

func uploadLarge(c *client, remote, local string, size int64, sum string, force bool) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	_, _, err = uploadShared(c, f, remote, size, sum, force)
	return err
}

func uploadShared(c *client, f *os.File, remote string, size int64, sum string, force bool) (proto.PutReply, string, error) {
	req := proto.PutReq{Path: remote, Size: size, Sha256: sum, Force: force}
	reply, err := c.registerUpload(req)
	if err != nil {
		return reply, "", err
	}
	if reply.Done || reply.Same {
		return reply, "", nil
	}
	plan, err := makeBlockPlan(size, reply.Chunk, reply.Z)
	if err != nil {
		c.abandonTransfer(reply.Xfer, reply.Conns)
		return reply, "", err
	}
	done := make([]bool, plan.count)
	if err = station.ExpandRanges(reply.Have, done); err != nil {
		c.abandonTransfer(reply.Xfer, reply.Conns)
		return reply, "", err
	}
	blocks, progress := plan.pending("传", done)
	err = c.fileStreams(reply.Xfer, reply.Conns, blocks, func(conn net.Conn, i int) error {
		wire, err := plan.upload(conn, f, i)
		if err == nil {
			progress.add(plan.length(i), wire)
		}
		return err
	}, func(conn net.Conn) error {
		if err := transferFrame(conn, "commit", struct{}{}); err != nil {
			return err
		}
		return receiveTransfer(conn, "ok", &struct{}{}, progress.checking)
	})
	return reply, progress.summary(time.Now()), err
}

func runPut(c *client, args []string, jsonOut bool) error { return runTransfer(c, args, jsonOut, true) }
func runGet(c *client, args []string, jsonOut bool) error {
	return runTransfer(c, args, jsonOut, false)
}

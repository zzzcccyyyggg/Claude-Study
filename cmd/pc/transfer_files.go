package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

// The original budget is per get invocation, shared across all sources and
// computed using uncompressed bytes. The protocol reserves zero for unlimited.
type getBudget struct {
	unrestricted bool
	remaining    int64
}

func newGetBudget(yes bool) *getBudget { return &getBudget{yes, station.ConfirmFileBytes} }
func (b *getBudget) maxBytes() int64 {
	if b.unrestricted {
		return 0
	}
	return max(1, b.remaining)
}
func (b *getBudget) check(n int64) error {
	if n < 0 {
		return errors.New("下载文件长度无效")
	}
	if !b.unrestricted && n > b.remaining {
		return &remoteError{Code: "toolarge", Msg: fmt.Sprintf("文件有 %s，本次还可取 %s。确定要取到这台服务器上就加 --yes", transferSize(n), transferSize(b.remaining))}
	}
	return nil
}
func (b *getBudget) reserve(n int64) error {
	if err := b.check(n); err != nil {
		return err
	}
	if !b.unrestricted {
		b.remaining -= n
	}
	return nil
}

func transferRemote(raw string) (string, error) {
	for strings.HasPrefix(raw, "./") {
		raw = raw[2:]
	}
	raw = strings.TrimLeft(raw, "/")
	if raw == "." {
		raw = ""
	}
	return station.CleanRel(raw)
}

func openSharedInput(name string) (*os.File, os.FileInfo, error) {
	p, err := localFilePath(name)
	if err != nil {
		return nil, nil, err
	}
	dir, err := realDir(filepath.Dir(p), false)
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	leaf := filepath.Base(p)
	info, err := dir.Lstat(leaf)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || transferLink(info) || info.Size() < 0 || info.Size() > pcMaxFile {
		return nil, nil, errors.New("本地文件长度或类型无效")
	}
	f, err := dir.OpenFile(leaf, os.O_RDONLY|transferNoFollow, 0)
	if err != nil {
		return nil, nil, err
	}
	if !sameInput(f, info) {
		f.Close()
		return nil, nil, errors.New("本地文件在打开期间发生变化")
	}
	return f, info, nil
}
func sameInput(f *os.File, st os.FileInfo) bool {
	now, err := f.Stat()
	return err == nil && now.Mode().IsRegular() && os.SameFile(now, st) && now.Size() == st.Size() && now.ModTime().Equal(st.ModTime())
}
func measureInput(f *os.File, size int64) (string, error) {
	sum := sha256.New()
	buf := make([]byte, 1<<20)
	var done int64
	last := time.Now()
	src := io.LimitReader(f, size+1)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			sum.Write(buf[:n])
			done += int64(n)
			if size > 1<<30 && time.Since(last) > 5*time.Second {
				fmt.Fprintf(os.Stderr, "正在算校验：%d%%\n", done*100/size)
				last = time.Now()
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	if done != size {
		return "", errors.New("本地文件在读取期间发生变化")
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// Fast source-side quota check. The station still makes the decision
// against the real disk and may reuse a file of the same length.
func precheckRoom(c *client, remote string, size int64) error {
	if size < 256<<20 {
		return nil
	}
	// The local tree walk and openSharedInput have succeeded.
	c.afterLocalRead("status")
	var status proto.PcStatus
	if c.call("status", nil, &status) != nil || status.LimitMB <= 0 || status.UsedMB < 0 ||
		status.LimitMB > 1<<40 || status.UsedMB > 1<<40 ||
		(status.UsedMB<<20)+size <= (status.LimitMB+1)<<20 {
		return nil
	}
	previous, err := listFolder(c, remote)
	if err == nil && !previous.Dir && len(previous.Entries) > 0 && previous.Entries[0].Size == size {
		return nil
	}
	return &remoteError{Code: "quota", Msg: fmt.Sprintf("算力站文件夹满了，上限 %s，已经用了 %s，这个文件 %s",
		transferSize(status.LimitMB<<20), transferSize(status.UsedMB<<20), transferSize(size))}
}

type fileReceipt struct {
	summary    string
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	SHA        string `json:"sha256"`
	Uploaded   bool   `json:"uploaded,omitempty"`
	Downloaded bool   `json:"downloaded,omitempty"`
	Same       bool   `json:"same,omitempty"`
	From       string `json:"from,omitempty"`
}

func putSharedFile(c *client, local, remote string, force bool) (fileReceipt, error) {
	var result fileReceipt
	f, st, err := openSharedInput(local)
	if err != nil {
		return result, err
	}
	defer f.Close()
	n := st.Size()
	if err = precheckRoom(c, remote, n); err != nil {
		return result, err
	}
	var reply proto.PutReply
	var digest, summary string
	if n <= station.InlineBytes {
		data, e := io.ReadAll(io.LimitReader(f, station.InlineBytes+1))
		if e != nil {
			return result, e
		}
		if int64(len(data)) != n || !sameInput(f, st) {
			return result, errors.New("本地文件在读取期间发生变化")
		}
		hash := sha256.Sum256(data)
		digest = hex.EncodeToString(hash[:])
		req := proto.PutReq{Path: remote, Size: n, Force: force, Sha256: digest, Data: data}
		c.afterLocalRead("put")
		if reply, err = c.registerUpload(req); err != nil {
			return result, err
		}
		if !reply.Done && !reply.Same {
			return result, errors.New("上传回执无效")
		}
	} else {
		digest, err = measureInput(f, n)
		if err != nil {
			return result, err
		}
		if !sameInput(f, st) {
			return result, errors.New("本地文件在计算校验期间发生变化")
		}
		c.afterLocalRead("put")
		reply, summary, err = uploadShared(c, f, remote, n, digest, force)
		if err != nil {
			return result, err
		}
	}
	result = fileReceipt{summary: summary, Path: remote, Size: n, SHA: digest, Uploaded: true, Same: reply.Same || reply.Done && reply.From != "", From: reply.From}
	return result, nil
}

func getSharedFile(c *client, remote, local string, force bool, budget *getBudget) (fileReceipt, error) {
	var result fileReceipt
	dest, err := localDestination(local, force)
	if err != nil {
		return result, err
	}
	defer dest.dir.Close()
	req := proto.GetReq{Path: remote, Free: dest.free, Max: budget.maxBytes()}
	reply, err := c.registerDownload(req)
	if err != nil {
		var e *remoteError
		if errors.As(err, &e) && e.Code == "toolarge" {
			return result, fmt.Errorf("%w，确定要取到这台服务器上就加 --yes", err)
		}
		return result, err
	}
	handedOff := false
	defer func() {
		if !handedOff && reply.Xfer != "" {
			c.abandonTransfer(reply.Xfer, reply.Conns)
		}
	}()
	meta := reply.GetReply
	if meta.Size > dest.free {
		return result, &remoteError{Code: "nospace", Msg: "这台服务器剩的空间不够"}
	}
	if err = budget.reserve(meta.Size); err != nil {
		return result, err
	}
	var summary string
	digest := meta.Sha256
	if meta.Xfer == "" {
		if meta.Size > station.InlineBytes || int64(len(meta.Data)) != meta.Size || meta.Chunk != 0 || meta.Conns != 0 {
			return result, errors.New("下载回执无效")
		}
		h := sha256.Sum256(meta.Data)
		if hex.EncodeToString(h[:]) != digest {
			return result, errors.New("下载文件校验失败")
		}
		if _, err = dest.writeBytes(dest.leaf, dest.initial, meta.Data); err != nil {
			return result, err
		}
	} else {
		handedOff = true
		digest, summary, err = receiveShared(c, dest, remote, meta)
		if err != nil {
			return result, err
		}
	}
	return fileReceipt{summary: summary, Path: local, Size: meta.Size, SHA: digest, Downloaded: true}, nil
}

func (f fileReceipt) output(asJSON bool) error {
	if asJSON {
		return printJSON(f)
	}
	label := pcDisplay(f.Path, 300)
	detail := f.summary
	if detail == "" {
		detail = transferSize(f.Size)
	}
	var err error
	switch {
	case f.Downloaded:
		_, err = fmt.Fprintf(os.Stdout, "已取到 %s（%s）\n", label, detail)
	case f.Same && f.From != "":
		_, err = fmt.Fprintf(os.Stdout, "电脑上已有同样内容的「%s」，在电脑上复制了一份放到「%s」，没有再传\n", pcDisplay(f.From, 300), label)
	case f.Same:
		_, err = fmt.Fprintf(os.Stdout, "电脑上的「%s」已经是同样的内容，没有再传\n", label)
	default:
		_, err = fmt.Fprintf(os.Stdout, "已放好「%s」（%s）\n", label, detail)
	}
	return err
}

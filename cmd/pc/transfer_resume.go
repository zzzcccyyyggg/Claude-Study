package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

const partialSuffix = ".传输中"

// The sidecar is interoperable with the deployed Python pc. Ranges are
// zero-based inclusive. A completed bitmap is never the final checksum.
type downloadRecord struct {
	Path  string    `json:"path"`
	Size  int64     `json:"size"`
	MTime time.Time `json:"mtime"`
	Chunk int       `json:"chunk"`
	Done  [][2]int  `json:"done"`
}

type partialDownload struct {
	*transferDestination
	part, side string
	file       *os.File
	sideInfo   os.FileInfo
	plan       blockPlan
	record     downloadRecord
	done       []bool
	mu         sync.Mutex
}

func (x *partialDownload) readRecord() (downloadRecord, error) {
	var rec downloadRecord
	info, err := x.dir.Lstat(x.side)
	if os.IsNotExist(err) {
		return rec, nil
	}
	if err != nil {
		return rec, err
	}
	if !info.Mode().IsRegular() || transferLink(info) || info.Size() > 8<<20 {
		return rec, errors.New("下载记录类型或大小无效")
	}
	f, err := x.dir.OpenFile(x.side, os.O_RDONLY|transferNoFollow, 0)
	if err != nil {
		return rec, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) || !ownedTransferFile(f) {
		return rec, errors.New("下载记录不可用")
	}
	b, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(b)) != info.Size() || !x.matches(x.side, info) ||
		json.Unmarshal(b, &rec) != nil || rec.Path == "" || rec.Size <= 0 || rec.Chunk <= 0 {
		return rec, errors.New("下载记录无效，已保留原文件")
	}
	fields, ok := exactPCFields(b, "path", "size", "mtime", "chunk", "done")
	if !ok || !explicitTransferRanges(fields["done"], maxTransferBlocks) {
		return rec, errors.New("下载记录范围无效，已保留原文件")
	}
	x.sideInfo = info
	return rec, nil
}

func (x *partialDownload) save() error {
	x.record.Done = station.DoneRanges(x.done)
	if x.record.Done == nil {
		x.record.Done = [][2]int{}
	}
	b, err := json.Marshal(x.record)
	if err != nil {
		return err
	}
	if len(b) > 8<<20 {
		return errors.New("下载记录超出上限")
	}
	info, err := x.writeBytes(x.side, x.sideInfo, b)
	if err == nil {
		x.sideInfo = info
	}
	return err
}

func beginPartial(d *transferDestination, remote string, meta proto.GetReply, plan blockPlan) (*partialDownload, error) {
	x := &partialDownload{
		transferDestination: d, part: d.leaf + partialSuffix, side: d.leaf + partialSuffix + ".json",
		plan: plan, done: make([]bool, plan.count),
		record: downloadRecord{Path: remote, Size: meta.Size, MTime: meta.MTime, Chunk: meta.Chunk},
	}
	old, err := x.readRecord()
	if err != nil {
		return nil, err
	}
	info, err := d.dir.Lstat(x.part)
	fresh := os.IsNotExist(err)
	if !fresh {
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || transferLink(info) || x.sideInfo == nil && info.Size() != 0 {
			return nil, errors.New("下载临时路径已占用，未覆盖")
		}
	}
	flags := os.O_RDWR | transferNoFollow
	if fresh {
		flags |= os.O_CREATE | os.O_EXCL
	}
	f, err := d.dir.OpenFile(x.part, flags, 0600)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			created, _ := f.Stat()
			f.Close()
			if fresh && created != nil {
				_ = d.removeIfSame(x.part, created)
			}
		}
	}()
	current, err := f.Stat()
	if err != nil || !current.Mode().IsRegular() || !ownedTransferFile(f) || !fresh && !os.SameFile(info, current) ||
		lockPartial(f) != nil || !d.matches(x.part, current) {
		return nil, errors.New("下载临时文件正在使用或已变化")
	}
	// Another writer may have completed between the record read and
	// acquiring the file lock. Never trust an earlier generation.
	if x.sideInfo != nil && !d.matches(x.side, x.sideInfo) {
		return nil, errors.New("下载记录在准备阶段发生变化")
	}
	x.file = f
	if !fresh && old.Path == remote && old.Size == meta.Size && old.MTime.Equal(meta.MTime) && old.Chunk == meta.Chunk &&
		current.Size() <= meta.Size && station.ExpandRanges(old.Done, x.done) == nil {
		for i, complete := range x.done {
			if complete && plan.offset(i)+int64(plan.length(i)) > current.Size() {
				x.done[i] = false
			}
		}
	} else {
		clear(x.done)
		if err := x.save(); err != nil {
			return nil, err
		}
		if err := f.Truncate(0); err != nil {
			return nil, err
		}
	}
	ok = true
	return x, nil
}

func (x *partialDownload) writeBlock(i int, b []byte) error {
	if len(b) == 0 || len(b) != x.plan.length(i) {
		return errors.New("下载分块长度不符")
	}
	n, err := x.file.WriteAt(b, x.plan.offset(i))
	if err != nil {
		return err
	}
	if n != len(b) {
		return io.ErrShortWrite
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if err := x.file.Sync(); err != nil {
		return err
	}
	x.done[i] = true
	return x.save()
}

func (x *partialDownload) finish(expected, stationSum string, size *int64) (digest string, resultErr error) {
	// Closing the file unlocks its inode. Keep that lock through publication
	// and cleanup, otherwise a second download could truncate the published
	// file after the final hash check but before the directory rename.
	defer func() {
		resultErr = errors.Join(resultErr, x.file.Close())
		x.file = nil
	}()
	if err := x.file.Sync(); err != nil {
		return "", err
	}
	info, err := x.file.Stat()
	if err != nil {
		return "", err
	}
	if !x.matches(x.part, info) || !x.matches(x.side, x.sideInfo) || !ownedTransferFile(x.file) {
		return "", errors.New("下载文件或记录在传输中发生变化")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.NewSectionReader(x.file, 0, x.record.Size))
	if err != nil {
		return "", err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !x.matches(x.part, info) || !x.matches(x.side, x.sideInfo) || !ownedTransferFile(x.file) {
		return "", errors.New("下载文件或记录在最终校验期间发生变化")
	}
	if n != x.record.Size || info.Size() != n || size != nil && *size != n ||
		got != stationSum || expected != "" && got != expected {
		return "", errors.Join(errors.New("整个文件校验不对，请重新取"), x.removeIfSame(x.part, info), x.removeIfSame(x.side, x.sideInfo))
	}
	if err := x.publish(x.part, info, x.leaf, x.initial); err != nil {
		return "", err
	}
	return got, x.removeIfSame(x.side, x.sideInfo)
}

func receiveShared(c *client, d *transferDestination, remote string, meta proto.GetReply) (string, string, error) {
	plan, err := makeBlockPlan(meta.Size, meta.Chunk, meta.Z)
	if err != nil || meta.Xfer == "" || meta.Conns < 1 || meta.Conns > station.MaxConnections || len(meta.Data) != 0 {
		c.abandonTransfer(meta.Xfer, meta.Conns)
		return "", "", errors.New("下载分块登记无效")
	}
	part, err := beginPartial(d, remote, meta, plan)
	if err != nil {
		c.abandonTransfer(meta.Xfer, meta.Conns)
		return "", "", err
	}
	defer func() {
		if part.file != nil {
			part.file.Close()
		}
	}()
	missing, progress := plan.pending("取", part.done)
	var reply struct {
		Size   *int64 `json:"size"`
		Sha256 string `json:"sha256"`
	}
	err = c.fileStreams(meta.Xfer, meta.Conns, missing, func(conn net.Conn, i int) error {
		data, wire, e := plan.download(conn, i)
		if e != nil {
			return e
		}
		if e = part.writeBlock(i, data); e == nil {
			progress.add(len(data), wire)
		}
		return e
	}, func(conn net.Conn) error {
		if e := transferFrame(conn, "sum", struct{}{}); e != nil {
			return e
		}
		return receiveTransfer(conn, "ok", &reply, progress.total, progress.checking)
	})
	if err != nil {
		return "", "", err
	}
	digest, err := part.finish(meta.Sha256, reply.Sha256, reply.Size)
	return digest, progress.summary(time.Now()), err
}

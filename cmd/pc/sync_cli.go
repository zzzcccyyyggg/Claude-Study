package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// pc sync uses the same manifest transaction as the assistant route. The
// command only reads a local project and sends predeclared files. It never
// opens a shell or resolves a path inside the guest.
type syncBlob struct {
	path string
	data []byte
	size int64
	hash string
}

type localSyncProject struct {
	project string
	entries []vmproto.ProjectSyncEntry
	blobs   map[string]syncBlob
	bytes   int64
}

type syncPutReply struct {
	Xfer  string   `json:"xfer"`
	Conns int      `json:"conns"`
	Chunk int      `json:"chunk"`
	Z     []string `json:"z,omitempty"`
}

type syncReport struct {
	Project   string   `json:"project"`
	Path      string   `json:"path"`
	DryRun    bool     `json:"dry_run"`
	Entries   int      `json:"entries"`
	Needed    int      `json:"needed"`
	Bytes     int64    `json:"bytes"`
	Deletes   []string `json:"deletes,omitempty"`
	Backups   []string `json:"backups,omitempty"`
	BackupDir string   `json:"backup_dir,omitempty"`
}

var syncPrivateNames = map[string]bool{
	".aws": true, ".ssh": true, ".gnupg": true, ".kube": true,
	".credentials.json": true, ".azure": true, ".codex": true,
	".claude": true, ".config": true,
}

func syncPrivatePart(name string) bool { return syncPrivateNames[strings.ToLower(name)] }

func syncProjectName(root string) string {
	name := filepath.Base(root)
	if vmproto.ValidSyncProject(name) {
		return name
	}
	return "pc-sync"
}

func hashSyncFile(path string, size int64) ([]byte, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() || before.Size() != size {
		return nil, "", errors.New("项目文件在读取期间发生变化")
	}
	h := sha256.New()
	var data []byte
	if size <= vmproto.MaxSyncInline {
		data, err = io.ReadAll(io.LimitReader(f, size+1))
		if err == nil && int64(len(data)) != size {
			err = errors.New("项目文件长度不符")
		}
		if err == nil {
			_, err = h.Write(data)
		}
	} else {
		var n int64
		n, err = io.Copy(h, io.LimitReader(f, size+1))
		if err == nil && n != size {
			err = errors.New("项目文件长度不符")
		}
	}
	if err != nil {
		return nil, "", err
	}
	after, statErr := f.Stat()
	if statErr != nil || !after.Mode().IsRegular() || after.Size() != size {
		return nil, "", errors.New("项目文件在读取期间发生变化")
	}
	return data, hex.EncodeToString(h.Sum(nil)), nil
}

func buildLocalSyncProject(raw string, withGit bool) (localSyncProject, error) {
	var out localSyncProject
	if raw == "" {
		return out, errors.New("项目目录无效")
	}
	root, err := filepath.Abs(raw)
	if err != nil {
		return out, errors.New("项目目录无效")
	}
	rootInfo, err := os.Lstat(root)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode()&os.ModeSymlink != 0 {
		return out, errors.New("项目目录无效")
	}
	out.project = syncProjectName(root)
	out.blobs = make(map[string]syncBlob)
	err = filepath.WalkDir(root, func(pathname string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, pathname)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		parts := strings.Split(rel, "/")
		if !withGit && strings.EqualFold(parts[0], ".git") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		for _, part := range parts {
			if syncPrivatePart(part) {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("项目不允许符号链接：%s", rel)
		}
		if entry.IsDir() {
			e := vmproto.ProjectSyncEntry{Path: rel, Kind: "dir"}
			if err := e.Validate(); err != nil {
				return err
			}
			out.entries = append(out.entries, e)
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("项目包含不支持的文件：%s", rel)
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("项目文件无法读取：%s", rel)
		}
		size := info.Size()
		if size < 0 || size > vmproto.MaxSyncFile {
			return fmt.Errorf("项目文件超过 2 GiB：%s", rel)
		}
		if out.bytes > vmproto.MaxSyncTotal-size {
			return errors.New("项目总大小超过 10 GiB")
		}
		data, hash, err := hashSyncFile(pathname, size)
		if err != nil {
			return err
		}
		e := vmproto.ProjectSyncEntry{Path: rel, Kind: "file", Size: size, Hash: hash, Exec: info.Mode()&0111 != 0}
		if err := e.Validate(); err != nil {
			return err
		}
		out.entries = append(out.entries, e)
		if _, ok := out.blobs[hash]; !ok {
			out.blobs[hash] = syncBlob{path: pathname, data: data, size: size, hash: hash}
		}
		out.bytes += size
		return nil
	})
	if err != nil {
		return localSyncProject{}, err
	}
	sort.Slice(out.entries, func(i, j int) bool { return out.entries[i].Path < out.entries[j].Path })
	if len(out.entries) == 0 {
		return localSyncProject{}, errors.New("项目目录没有可同步的文件")
	}
	if len(out.entries) > vmproto.MaxSyncEntries {
		return localSyncProject{}, errors.New("项目清单条目过多")
	}
	return out, nil
}

func newSyncID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func syncDigest(text string) bool {
	if len(text) != 64 {
		return false
	}
	for _, r := range text {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

func validSyncItemPath(value string) bool {
	return vmproto.ProjectSyncEntry{Kind: "dir", Path: value}.Validate() == nil
}

func uploadSyncLarge(path string, size int64, grant syncPutReply, open func(string, int) (net.Conn, error)) error {
	if grant.Xfer == "" || grant.Chunk != station.ChunkSize || grant.Conns < 1 || grant.Conns > station.MaxConnections || station.Blocks(size) == 0 || grant.Conns != station.Connections(station.Blocks(size)) {
		return errors.New("项目传输登记无效")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != size {
		return errors.New("项目文件在读取期间发生变化")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	lanes, err := openTransferLanesWith(grant.Xfer, grant.Conns, open)
	if err != nil {
		return err
	}
	defer closeTransferLanes(lanes)
	blocks := station.Blocks(size)
	indices := make([]int, blocks)
	for i := range indices {
		indices[i] = i
	}
	if err := parallelBlocks(len(lanes), indices, func() { closeTransferLanes(lanes) }, func(lane, index int) error {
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

func openTransferLanesWith(token string, count int, open func(string, int) (net.Conn, error)) ([]net.Conn, error) {
	if count < 1 || count > station.MaxConnections || open == nil {
		return nil, errors.New("传输连接数无效")
	}
	lanes := make([]net.Conn, 0, count)
	for lane := 0; lane < count; lane++ {
		conn, err := open(token, lane)
		if err != nil {
			closeTransferLanes(lanes)
			return nil, err
		}
		lanes = append(lanes, conn)
	}
	return lanes, nil
}

func runSync(c *client, args []string, jsonOut bool) error {
	dry, withGit := false, false
	var paths []string
	for _, arg := range args {
		switch arg {
		case "--试运行", "--dry-run":
			dry = true
		case "--带git", "--with-git":
			withGit = true
		default:
			if strings.HasPrefix(arg, "-") {
				return errors.New("用法：pc sync [--试运行] [--带git] 项目目录")
			}
			paths = append(paths, arg)
		}
	}
	if len(paths) != 1 {
		return errors.New("用法：pc sync [--试运行] [--带git] 项目目录")
	}
	src, err := buildLocalSyncProject(paths[0], withGit)
	if err != nil {
		return err
	}
	id, err := newSyncID()
	if err != nil {
		return err
	}
	base := vmproto.ProjectSyncRequest{Project: src.project, ID: id}
	call := func(q vmproto.ProjectSyncRequest, out *vmproto.ProjectSyncResult) error {
		q.Project, q.ID = base.Project, base.ID
		if q.Validate() != nil {
			return errors.New("同步请求参数无效")
		}
		return c.call("sync.project", q, out)
	}
	var reply vmproto.ProjectSyncResult
	if err = call(vmproto.ProjectSyncRequest{Op: "begin"}, &reply); err != nil {
		return err
	}
	active, committed, commitAttempt := true, false, false
	defer func() {
		if active && !committed && !commitAttempt {
			_ = call(vmproto.ProjectSyncRequest{Op: "abort"}, &vmproto.ProjectSyncResult{})
		}
	}()
	for off := 0; off < len(src.entries); off += vmproto.MaxSyncPage {
		end := min(off+vmproto.MaxSyncPage, len(src.entries))
		if err = call(vmproto.ProjectSyncRequest{Op: "manifest", Offset: int64(off), Entries: src.entries[off:end]}, &reply); err != nil {
			return err
		}
	}
	need := make(map[string]bool)
	seen := make(map[string]bool)
	deletes, backups := []string{}, []string{}
	offset := int64(0)
	for {
		if err = call(vmproto.ProjectSyncRequest{Op: "plan", Offset: offset}, &reply); err != nil {
			return err
		}
		if reply.Next < offset || reply.Next != offset+int64(len(reply.Items)) || reply.Next > 3*vmproto.MaxSyncEntries || !reply.Done && len(reply.Items) == 0 {
			return errors.New("同步计划分页无效")
		}
		for _, item := range reply.Items {
			key := item.Kind + "\x00" + item.Value
			if seen[key] {
				return errors.New("同步计划包含重复项")
			}
			seen[key] = true
			switch item.Kind {
			case "need":
				if !syncDigest(item.Value) {
					return errors.New("同步计划引用了无效摘要")
				}
				if _, ok := src.blobs[item.Value]; !ok {
					return errors.New("同步计划引用了未知文件")
				}
				need[item.Value] = true
			case "delete":
				if !validSyncItemPath(item.Value) {
					return errors.New("同步计划删除路径无效")
				}
				deletes = append(deletes, item.Value)
			case "backup":
				if !validSyncItemPath(item.Value) {
					return errors.New("同步计划备份路径无效")
				}
				backups = append(backups, item.Value)
			default:
				return errors.New("同步计划类型无效")
			}
		}
		offset = reply.Next
		if reply.Done {
			break
		}
	}
	result := syncReport{Project: src.project, Path: "/home/dev/项目/in", DryRun: dry, Entries: len(src.entries), Needed: len(need), Deletes: deletes, Backups: backups}
	hashes := make([]string, 0, len(need))
	for hash := range need {
		hashes = append(hashes, hash)
	}
	sort.Strings(hashes)
	for _, hash := range hashes {
		blob := src.blobs[hash]
		result.Bytes += blob.size
		if dry {
			continue
		}
		if blob.size <= vmproto.MaxSyncInline {
			if blob.data == nil && blob.size != 0 {
				return errors.New("项目小文件内容缺失")
			}
			if err = call(vmproto.ProjectSyncRequest{Op: "blob", Hash: hash, Data: blob.data, Final: true}, &reply); err != nil {
				return err
			}
			continue
		}
		var grant syncPutReply
		if err = c.call("sync.put", proto.SyncPut{Project: base.Project, ID: base.ID, SHA256: hash, Size: blob.size}, &grant); err != nil {
			return err
		}
		if err = uploadSyncLarge(blob.path, blob.size, grant, func(token string, lane int) (net.Conn, error) {
			return openTransfer(token, lane)
		}); err != nil {
			return err
		}
	}
	if dry {
		if err = call(vmproto.ProjectSyncRequest{Op: "abort"}, &reply); err != nil {
			return err
		}
		active = false
	} else {
		commitAttempt = true
		if err = call(vmproto.ProjectSyncRequest{Op: "commit"}, &reply); err != nil {
			return err
		}
		if !reply.Done {
			return errors.New("同步提交回执无效")
		}
		result.BackupDir = reply.BackupDir
		committed, active = true, false
	}
	if jsonOut {
		return printJSON(result)
	}
	if dry {
		_, err = fmt.Fprintf(os.Stdout, "试运行：清单 %d 项，需要传输 %d 份内容（%d 字节），删除 %d 项，备份 %d 项\n", result.Entries, result.Needed, result.Bytes, len(result.Deletes), len(result.Backups))
	} else {
		_, err = fmt.Fprintf(os.Stdout, "已同步到 %s，清单 %d 项，传输 %d 份内容，删除 %d 项\n", result.Path, result.Entries, result.Needed, len(result.Deletes))
		if result.BackupDir != "" {
			_, err = fmt.Fprintf(os.Stdout, "虚拟机里改过的文件已备份到 %s\n", result.BackupDir)
		}
	}
	return err
}

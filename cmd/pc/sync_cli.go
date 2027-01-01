package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// pc sync uses the same manifest transaction as the assistant route. The
// command only reads a local project and sends predeclared files. It never
// opens a shell or resolves a path inside the guest.
type localSyncProject struct {
	project string
	entries []vmproto.ProjectSyncEntry
	blobs   map[string]syncBlob
	files   []syncBlob
	bytes   int64
}

type syncPutReply struct {
	Done  bool     `json:"done,omitempty"`
	Same  bool     `json:"same,omitempty"`
	Xfer  string   `json:"xfer"`
	Conns int      `json:"conns"`
	Chunk int      `json:"chunk"`
	Have  [][2]int `json:"have,omitempty"`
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

func buildLocalSyncProject(raw string, withGit bool) (localSyncProject, error) {
	return buildCachedSyncProject(raw, withGit, syncStorage{})
}

func buildCachedSyncProject(raw string, withGit bool, store syncStorage) (localSyncProject, error) {
	var out localSyncProject
	if raw == "" {
		return out, errors.New("项目目录无效")
	}
	root, err := filepath.Abs(raw)
	if err != nil {
		return out, errors.New("项目目录无效")
	}
	if !syncRootAllowed(root) {
		return out, errors.New("不能同步家目录、登录信息目录或无效项目名")
	}
	dir, err := realDir(root, false)
	if err != nil {
		return out, errors.New("项目目录无效")
	}
	defer dir.Close()
	rules, err := syncIgnoreRules(root)
	if err != nil {
		return out, err
	}
	links := make(map[syncFileKey]uint64)
	out.project = syncProjectName(root)
	cachePath := store.scanPath(out.project)
	old := loadSyncScan(cachePath, root)
	out.blobs = make(map[string]syncBlob)
	err = fs.WalkDir(dir.FS(), ".", func(rel string, entry fs.DirEntry, walkErr error) error {
		if store.interrupted() {
			return context.Canceled
		}
		if walkErr != nil {
			return walkErr
		}
		if rel == "." {
			return nil
		}
		if !syncIncluded(rel, entry.Name(), entry.IsDir(), withGit, rules) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if len(out.entries) >= vmproto.MaxSyncEntries {
			return errors.New("项目清单条目过多")
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("项目文件无法读取：%s", safeScriptText(rel))
		}
		if entry.Type()&os.ModeSymlink != 0 || transferLink(info) {
			return fmt.Errorf("项目不允许符号链接：%s", safeScriptText(rel))
		}
		if entry.IsDir() && info.IsDir() {
			e := vmproto.ProjectSyncEntry{Path: rel, Kind: "dir"}
			if err := e.Validate(); err != nil {
				return err
			}
			out.entries = append(out.entries, e)
			return nil
		}
		if !entry.Type().IsRegular() || !info.Mode().IsRegular() {
			return fmt.Errorf("项目包含不支持的文件：%s", safeScriptText(rel))
		}
		size := info.Size()
		if size < 0 || size > vmproto.MaxSyncFile {
			return fmt.Errorf("项目文件超过 2 GiB：%s", safeScriptText(rel))
		}
		if out.bytes > vmproto.MaxSyncTotal-size {
			return errors.New("项目总大小超过 10 GiB")
		}
		blob, _, err := scanSyncCached(filepath.Join(root, filepath.FromSlash(rel)), info, false, old[rel])
		if err != nil {
			return err
		}
		hash := blob.hash
		e := vmproto.ProjectSyncEntry{Path: rel, Kind: "file", Size: size, Hash: hash, Exec: info.Mode()&0111 != 0}
		if err := e.Validate(); err != nil {
			return err
		}
		out.entries = append(out.entries, e)
		out.files = append(out.files, blob)
		if blob.meta.links > 1 {
			links[blob.meta.key]++
		}
		if _, ok := out.blobs[hash]; !ok {
			out.blobs[hash] = blob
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
	for _, blob := range out.files {
		if blob.meta.links > 1 && links[blob.meta.key] != blob.meta.links {
			return localSyncProject{}, errors.New("硬链接还有文件名在同步范围以外")
		}
	}
	saveSyncScan(cachePath, root, out.files)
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

// Native request admission is checked before forwarding. Only the gate's
// exact rate-limit refusal proves that the command was never dispatched.
// A timeout, lost acknowledgement, or ordinary busy reply is ambiguous.
func syncRequest(c *client, kind string, body, out any, timeout time.Duration, pause func(time.Duration)) error {
	return nativeRequest(context.Background(), c, kind, body, out, timeout, pause)
}

func nativeRequest(ctx context.Context, c *client, kind string, body, out any, timeout time.Duration, pause func(time.Duration)) error {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.conn.SetDeadline(time.Now().Add(timeout)); err != nil {
			return err
		}
		err := c.call(kind, body, out)
		_ = c.conn.SetDeadline(time.Time{})
		var refused *remoteError
		if attempt >= 3 || !errors.As(err, &refused) || refused.Code != "busy" || refused.Msg != "每秒请求过多，请稍后再试" {
			return err
		}
		if pause != nil {
			pause(time.Second)
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (r stationRoute) runSync(c *client, args []string, jsonOut bool) error {
	store := syncStorageFor(c)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	store.ctx = ctx
	return r.runSyncAt(c, args, jsonOut, store)
}

func (r stationRoute) syncSelection(c *client, store syncStorage) error {
	if store.slot != r.target || store.route != syncCacheRoute(c.route, r.target) {
		return errors.New("同步请求的算力站不一致")
	}
	return r.nativeSelection(c)
}

func (r stationRoute) runSyncAt(c *client, args []string, jsonOut bool, store syncStorage) (resultErr error) {
	var tx *syncTransaction
	if store.ctx != nil {
		stop := context.AfterFunc(store.ctx, c.close)
		defer stop()
	}
	defer func() {
		if resultErr != nil && store.interrupted() {
			fmt.Fprintln(os.Stderr, "同步中断，可重跑同一条 pc sync 命令")
			resultErr = reportedExit(130)
		} else if tx != nil && syncOffline(resultErr) {
			resultErr = &remoteError{Code: "offline", Msg: "本地算力站断开了，重跑同一条 pc sync 命令可接着传"}
		}
	}()
	dry, withGit := false, false
	var paths []string
	flags := true
	for _, arg := range args {
		if !flags {
			paths = append(paths, arg)
			continue
		}
		switch arg {
		case "--":
			flags = false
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
	src, err := buildCachedSyncProject(paths[0], withGit, store)
	if err != nil {
		return err
	}
	// The native check is after a successful scan, even for a dry run.
	// Leave the previous transaction untouched until this same gate is ready.
	if err = r.syncSelection(c, store); err != nil {
		return err
	}
	supported := func(st proto.PcStatus) bool { return st.VMSyncSupported }
	if err = r.readyForNative(c, supported, false, currentPortClock); err != nil {
		return err
	}
	if err = r.syncSelection(c, store); err != nil {
		return err
	}
	if store.interrupted() {
		return context.Canceled
	}
	tx, err = store.acquire(src.project)
	if err != nil {
		return err
	}
	defer tx.close()
	id, err := newSyncID()
	if err != nil {
		return err
	}
	base := vmproto.ProjectSyncRequest{Project: src.project, ID: id}
	call := syncCallProject(c, base)
	if err = tx.prepare(id, call); err != nil {
		return err
	}
	var reply vmproto.ProjectSyncResult
	if err = call(vmproto.ProjectSyncRequest{Op: "begin"}, &reply); err != nil {
		return err
	}
	finishing := false
	defer func() {
		if !finishing && !store.interrupted() && !syncOffline(resultErr) {
			if e := call(vmproto.ProjectSyncRequest{Op: "abort"}, &vmproto.ProjectSyncResult{}); e == nil {
				_ = tx.save("")
			}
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
		if len(reply.Items) > vmproto.MaxSyncPage || reply.Next < offset || reply.Next != offset+int64(len(reply.Items)) || reply.Next > 3*vmproto.MaxSyncEntries || !reply.Done && len(reply.Items) == 0 {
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
	sort.Strings(backups)
	sort.Strings(deletes)
	result := syncReport{Project: src.project, Path: "/home/dev/项目/" + src.project, DryRun: dry, Entries: len(src.entries), Needed: len(need), Deletes: deletes, Backups: backups}
	hashes := make([]string, 0, len(need))
	for hash := range need {
		hashes = append(hashes, hash)
	}
	sort.Strings(hashes)
	for _, hash := range hashes {
		if store.interrupted() {
			return context.Canceled
		}
		blob := src.blobs[hash]
		result.Bytes += blob.size
		if dry {
			continue
		}
		if blob.size <= vmproto.MaxSyncInline {
			f, openErr := blob.reopen()
			if openErr != nil {
				return openErr
			}
			_, _, data, readErr := blob.digest(f, 1<<20, false, true)
			_ = f.Close()
			if readErr != nil {
				return readErr
			}
			if err = call(vmproto.ProjectSyncRequest{Op: "blob", Hash: hash, Data: data, Final: true}, &reply); err != nil {
				return err
			}
			continue
		}
		if err = blob.sendLarge(c, func() (syncPutReply, error) {
			var grant syncPutReply
			// The gate assigns xfer; it is never supplied by a reservation.
			request := map[string]any{"project": base.Project, "id": base.ID, "sha256": hash, "size": blob.size}
			e := syncRequest(c, "sync.put", request, &grant, 45*time.Second, time.Sleep)
			return grant, e
		}); err != nil {
			return err
		}
	}
	if dry {
		finishing = true
		if err = call(vmproto.ProjectSyncRequest{Op: "abort"}, &reply); err != nil {
			return err
		}
	} else {
		if err = verifySyncSources(src.files); err != nil {
			return err
		}
		if store.interrupted() {
			return context.Canceled
		}
		finishing = true
		if err = call(vmproto.ProjectSyncRequest{Op: "commit"}, &reply); err != nil {
			return err
		}
		if !reply.Done {
			return errors.New("同步提交回执无效")
		}
		if reply.BackupDir != "" && (!strings.HasPrefix(reply.BackupDir, "/home/dev/.pc/sync/盖掉之前/") ||
			!validSyncItemPath(strings.TrimPrefix(reply.BackupDir, "/home/dev/"))) {
			return errors.New("算力站回复的备份目录不对")
		}
		result.BackupDir = reply.BackupDir
	}
	if err = tx.save(""); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(result)
	}
	if dry {
		_, err = fmt.Fprintf(os.Stdout, "试运行：清单 %d 项，预计传输 %d 份不同内容（%d 字节），删除 %d 项，备份 %d 项\n", result.Entries, result.Needed, result.Bytes, len(result.Deletes), len(result.Backups))
	} else {
		_, err = fmt.Fprintf(os.Stdout, "已同步到 %s，清单 %d 项，传输 %d 份内容，删除 %d 项\n", result.Path, result.Entries, result.Needed, len(result.Deletes))
		if err == nil && len(result.Backups) != 0 {
			line := "虚拟机里改过的文件已备份"
			if result.BackupDir != "" {
				line += "到 " + safeScriptText(result.BackupDir)
			}
			_, err = fmt.Fprintln(os.Stdout, line)
			for _, rel := range result.Backups {
				if err != nil {
					break
				}
				_, err = fmt.Fprintln(os.Stdout, "  "+safeScriptText(rel))
			}
		}
	}
	return err
}

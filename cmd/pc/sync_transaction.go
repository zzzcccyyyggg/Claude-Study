package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"wscompute/vmproto"
)

type syncStorage struct {
	root  string
	slot  int
	route string
	ctx   context.Context
}

func (s syncStorage) interrupted() bool { return s.ctx != nil && s.ctx.Err() != nil }

// Cache names follow the selected slot. A custom socket is a separate
// namespace and can never consume an ordinary station's pending receipt.
func syncStorageFor(c *client) syncStorage {
	root := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(root) {
		// Anonymous in-memory clients must supply an explicit test directory.
		if c == nil || !filepath.IsAbs(c.route) {
			return syncStorage{}
		}
		conn := c.conn
		if control, ok := conn.(*transferControl); ok {
			conn = control.Conn
		}
		if _, ok := conn.(*net.UnixConn); !ok {
			return syncStorage{}
		}
		home, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(home) {
			return syncStorage{}
		}
		root = filepath.Join(home, ".cache")
	}
	n := int(oneShotStation.Load())
	if n < 1 || n > 3 {
		n = 1
	}
	s := syncStorage{root: root, slot: n}
	if c != nil {
		s.route = syncCacheRoute(c.route, n)
	}
	return s
}

func syncCacheRoute(path string, slot int) string {
	if path == "" || path == stationSocketPath(defaultGate, slot) {
		return ""
	}
	return fmt.Sprintf("endpoint-%x", sha256.Sum256([]byte(path)))
}

func (s syncStorage) txPath(project string) string {
	if !filepath.IsAbs(s.root) || s.slot < 1 || s.slot > 3 || !vmproto.ValidSyncProject(project) {
		return ""
	}
	if s.slot != 1 {
		project += "@" + strconv.Itoa(s.slot)
	}
	return filepath.Join(s.root, "pc", "sync-tx", s.route, project+".json")
}

type syncTransaction struct {
	dir  *os.Root
	file *os.File
	name string
}

func (tx *syncTransaction) close() {
	_ = tx.file.Close()
	_ = tx.dir.Close()
}

var errSyncCacheMode = errors.New("同步会话缓存的权限不对")

func privateSyncFile(f *os.File, dir *os.Root, name string) bool {
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !ownedTransferFile(f) ||
		runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		return false
	}
	named, err := dir.Lstat(name)
	return err == nil && named.Mode().IsRegular() && !transferLink(named) && os.SameFile(st, named)
}

// Never replace the lock file: all contenders must lock the same inode.
// The .json suffix is historical. The contents are exactly 32 hex bytes.
func (s syncStorage) acquire(project string) (*syncTransaction, error) {
	path := s.txPath(project)
	if path == "" {
		return nil, errSyncCacheMode
	}
	parent, name := filepath.Split(path)
	dir, err := realDir(parent, true)
	if err != nil {
		return nil, err
	}
	st, err := dir.Lstat(name)
	if !os.IsNotExist(err) && (err != nil || !st.Mode().IsRegular() || transferLink(st)) {
		dir.Close()
		return nil, errSyncCacheMode
	}
	f, err := dir.OpenFile(name, os.O_RDWR|os.O_CREATE|transferNoFollow, 0600)
	if err != nil {
		dir.Close()
		return nil, err
	}
	tx := &syncTransaction{dir: dir, file: f, name: name}
	if st != nil {
		now, e := f.Stat()
		if e != nil || !os.SameFile(st, now) {
			tx.close()
			return nil, errSyncCacheMode
		}
	}
	if !privateSyncFile(f, dir, name) {
		tx.close()
		return nil, errSyncCacheMode
	}
	if err = lockPartial(f); err != nil {
		tx.close()
		return nil, errors.New("这个项目正在同步，请等待当前同步结束")
	}
	return tx, nil
}

func (tx *syncTransaction) previous() (string, error) {
	if !privateSyncFile(tx.file, tx.dir, tx.name) {
		return "", errSyncCacheMode
	}
	b, err := io.ReadAll(io.NewSectionReader(tx.file, 0, 33))
	if err != nil || len(b) != 32 {
		return "", err
	}
	for _, v := range b {
		if !(v >= '0' && v <= '9' || v >= 'a' && v <= 'f') {
			return "", nil
		}
	}
	return string(b), nil
}

func (tx *syncTransaction) save(id string) error {
	if !privateSyncFile(tx.file, tx.dir, tx.name) {
		return errSyncCacheMode
	}
	if id != "" {
		if _, err := tx.file.WriteAt([]byte(id), 0); err != nil {
			return err
		}
	}
	if err := tx.file.Truncate(int64(len(id))); err != nil {
		return err
	}
	return tx.file.Sync()
}

type syncProjectCall func(vmproto.ProjectSyncRequest, *vmproto.ProjectSyncResult) error

func (tx *syncTransaction) prepare(id string, call syncProjectCall) error {
	previous, err := tx.previous()
	if err != nil {
		return err
	}
	if previous != "" {
		err = call(vmproto.ProjectSyncRequest{Op: "abort", ID: previous}, &vmproto.ProjectSyncResult{})
		var remote *remoteError
		if err != nil && (!errors.As(err, &remote) || remote.Code != "sync_expired") {
			return err
		}
	}
	return tx.save(id)
}

func syncOffline(err error) bool {
	var pathErr *os.PathError
	var linkErr *os.LinkError
	if errors.As(err, &pathErr) || errors.As(err, &linkErr) {
		return false
	}
	var remote *remoteError
	return pcConnectionLost(err) || errors.As(err, &remote) && remote.Code == "offline"
}

func syncCallProject(c *client, base vmproto.ProjectSyncRequest) syncProjectCall {
	return func(q vmproto.ProjectSyncRequest, out *vmproto.ProjectSyncResult) error {
		q.Project = base.Project
		if q.ID == "" {
			q.ID = base.ID
		} else if q.Op != "abort" {
			return errors.New("同步会话编号无效")
		}
		if q.Validate() != nil {
			return errors.New("同步请求参数无效")
		}
		timeout := 45 * time.Second
		if q.Op == "plan" || q.Op == "commit" {
			timeout = 31 * time.Minute
			// Preserve omitted versus explicit null fields through validation.
			var raw json.RawMessage
			if err := syncRequest(c, "sync.project", q, &raw, timeout, time.Sleep); err != nil {
				return err
			}
			var result vmproto.ProjectSyncResult
			var err error
			if q.Op == "plan" {
				result, err = decodeSyncPlanReply(raw, q.Offset)
			} else {
				result, err = vmproto.DecodeProjectCommitReply(raw)
			}
			if err != nil {
				return err
			}
			*out = result
			return nil
		}
		// Never inherit a preceding page's Done flag or item list.
		var result *vmproto.ProjectSyncResult
		if err := syncRequest(c, "sync.project", q, &result, timeout, time.Sleep); err != nil {
			return err
		}
		if result == nil {
			return errors.New("同步回复无效")
		}
		*out = *result
		return nil
	}
}

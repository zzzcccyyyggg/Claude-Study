// The disk backend is for a dedicated, user-owned reconstruction directory.
// The VM's logical /home/dev maps to that directory, never the real home.
package vmagent

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
	"wscompute/vmproto"
)

const (
	sessionTTL = 15 * time.Minute
	stateDir   = ".pc/sync"
	projectDir = "项目"
	marker     = ".wscompute-replay"
)

type DiskProjects struct {
	mu   sync.Mutex
	root *os.Root
	tx   *projectTransaction
	view *projectView
	now  func() time.Time
}

func OpenDiskProjects(base string) (*DiskProjects, error) {
	if !filepath.IsAbs(base) {
		return nil, errors.New("need a dedicated absolute root")
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(base)
	if err != nil || !info.IsDir() {
		return nil, errors.New("expected a private directory")
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			root.Close()
		}
	}()
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		if err = root.WriteFile(marker, []byte("offline-v1\n"), 0600); err != nil {
			return nil, err
		}
	} else if content, e := root.ReadFile(marker); e != nil || string(content) != "offline-v1\n" {
		return nil, errors.New("directory is in use and is not a replay root")
	}
	for _, name := range []string{".pc", stateDir, projectDir} {
		if err = root.Mkdir(name, 0700); err != nil && !os.IsExist(err) {
			return nil, err
		}
		if st, e := root.Lstat(name); e != nil || !st.IsDir() {
			return nil, errors.New("invalid state path")
		}
	}
	ok = true
	return &DiskProjects{root: root, now: time.Now}, nil
}

func (d *DiskProjects) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dropProject()
	return d.root.Close()
}

// A live manifest transaction holds the guest even between upload chunks.
func (d *DiskProjects) SyncActive() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tx != nil && d.now().Sub(d.tx.last) <= sessionTTL
}
func (d *DiskProjects) dropProject() {
	if tx := d.tx; tx != nil {
		// Only directories created by beginProject can be removed here.
		if _, err := d.root.Lstat(filepath.Join(tx.stage, "previous")); os.IsNotExist(err) && tx.stage == filepath.Join(stateDir, "work-"+tx.id) && d.view != nil && d.view.ownsStage(d.root, tx) {
			d.root.RemoveAll(tx.stage)
		}
		d.tx, d.view = nil, nil
	}
}
func (d *DiskProjects) beginProject(q request) error {
	if !filepath.IsLocal(q.Project) {
		return errors.New("invalid project")
	}
	tx := &projectTransaction{project: q.Project, id: q.ID, entries: manifest{}, old: manifest{}, last: d.now(),
		stage: filepath.Join(stateDir, "work-"+q.ID), partial: map[string]*syncDigest{},
		manifestFile: manifestPath(q.Project)}
	view, err := beginView(d.root, tx)
	if err != nil {
		return err
	}
	if view.metadata != nil {
		file, info, err := openCopySource(d.root, tx.manifestFile)
		if err != nil {
			return err
		}
		defer file.Close()
		if !unchanged(view.metadata, info) {
			return projectChanged("同步清单")
		}
		decode := json.NewDecoder(io.LimitReader(file, 128<<20))
		if decode.Decode(&tx.old) != nil || tx.old == nil || decode.Decode(new(any)) != io.EOF {
			return errors.New("已保存的同步清单无效")
		}
		var total int64
		for path, e := range tx.old {
			if path != e.Path || e.Validate() != nil {
				return errors.New("已保存的同步清单无效")
			}
			total += e.Size
			if len(tx.old) > vmproto.MaxSyncEntries || total > vmproto.MaxSyncTotal {
				return errors.New("已保存的同步清单超过上限")
			}
		}
	}
	if err = d.root.Mkdir(tx.stage, 0700); err != nil {
		return err
	}
	view.work, err = projectDirInfo(d.root, tx.stage)
	if err != nil {
		return err
	}
	d.tx, d.view = tx, view
	return nil
}

func (tx *projectTransaction) blob(root *os.Root, q request) error {
	n, needed := tx.needs[q.Hash]
	if !tx.planned || !needed {
		return &vmproto.Error{Code: "sync_incomplete", Msg: "同步计划未请求此哈希"}
	}
	partial := tx.partial[q.Hash]
	if partial == nil {
		partial = &syncDigest{}
	}
	if partial.n != q.Offset || q.Offset+int64(len(q.Data)) > n {
		return errors.New("内容块偏移不符")
	}
	dest := filepath.Join(tx.stage, q.Hash)
	name := dest + ".part"
	flags := os.O_WRONLY | os.O_APPEND
	if partial.n == 0 {
		flags |= os.O_CREATE | os.O_EXCL
	}
	file, err := root.OpenFile(name, flags, 0600)
	if err != nil {
		return err
	}
	reset := func() { root.Remove(name); delete(tx.partial, q.Hash) }
	if _, err = file.Write(q.Data); err == nil {
		_, err = partial.Write(q.Data)
	}
	if e := file.Close(); err == nil {
		err = e
	}
	if err != nil {
		reset()
		return err
	}
	if partial.private {
		reset()
		return &vmproto.Error{Code: "sync_private_key", Msg: "拒绝同步私钥"}
	}
	if !q.Final {
		tx.partial[q.Hash] = partial
		return nil
	}
	if partial.n != n || partial.digest() != q.Hash {
		reset()
		return errors.New("文件长度或 SHA-256 不符")
	}
	if err = root.Rename(name, dest); err != nil {
		reset()
		return err
	}
	delete(tx.partial, q.Hash)
	delete(tx.needs, q.Hash)
	return nil
}

func (d *DiskProjects) Apply(q request) (result, error) {
	if err := q.Validate(); err != nil {
		return result{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.tx != nil && d.now().Sub(d.tx.last) > sessionTTL {
		d.dropProject()
	}
	tx := d.tx
	if ok, err := tx.proceed(q); !ok {
		return result{}, err
	}
	if q.Op == "begin" {
		return result{}, d.beginProject(q)
	}
	tx.last = d.now()
	switch q.Op {
	case "abort":
		d.dropProject()
		return result{}, nil
	case "manifest":
		return result{}, tx.appendManifest(q)
	case "plan":
		if !tx.planned {
			if q.Offset != 0 {
				return result{}, errors.New("第一页从 0 开始")
			}
			if err := d.view.anchored(d.root, tx); err != nil {
				return result{}, err
			}
			// Do not expose a partial plan if a local source changes while
			// its contents are being staged for reuse.
			next := *tx
			if err := next.inspect(d.root, d.view); err != nil {
				return result{}, err
			}
			if err := next.plan(); err != nil {
				return result{}, err
			}
			if err := next.stageLocal(d.root); err != nil {
				return result{}, err
			}
			*tx = next
		}
		if q.Offset > int64(len(tx.items)) {
			return result{}, errors.New("计划分页越界")
		}
		return tx.page(q.Offset)
	case "want":
		n, ok := tx.needs[q.Hash]
		if !tx.planned || !ok {
			return result{}, errors.New("同步计划未请求此哈希")
		}
		return result{Size: n}, nil
	case "blob":
		if !d.view.ownsStage(d.root, tx) {
			return result{}, projectChanged("同步暂存目录")
		}
		return result{}, tx.blob(d.root, q)
	case "commit":
		if !tx.planned || len(tx.needs) > 0 {
			return result{}, &vmproto.Error{Code: "sync_incomplete", Msg: "计划需要的文件还没收齐"}
		}
		err := tx.commit(d.root, d.view, d.now())
		if err != nil {
			return result{}, err
		}
		d.dropProject()
		return result{BackupDir: tx.backupDir}, nil
	}
	return result{}, errors.New("unknown sync operation")
}

package vmagent

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"wscompute/vmproto"
)

func (tx *projectTransaction) dir() string { return filepath.Join(projectDir, tx.project) }
func (tx *projectTransaction) target(p string) string {
	return filepath.Join(tx.dir(), filepath.FromSlash(p))
}

// Keep file identities separate from the recovered protocol layouts. In
// particular, non-Linux projectVersion lacks a device and inode number.
type projectView struct {
	state, home, work, metadata os.FileInfo
	paths                       map[string]os.FileInfo
}

func projectChanged(p string) error {
	return &vmproto.Error{Code: "sync_changed", Msg: fmt.Sprintf("规划后 %q 又有变化，请重新同步", p)}
}

// Pin regular files and directories by handle, including on hosts where a
// path-based FileInfo may resolve its identity lazily. Never open a link.
func projectStat(root *os.Root, name string) (os.FileInfo, error) {
	st, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return st, nil
	}
	if !st.IsDir() && !st.Mode().IsRegular() {
		return nil, errors.New("项目中存在不支持的文件类型")
	}
	f, err := root.OpenFile(name, toolReadFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(st, actual) || st.Mode() != actual.Mode() {
		return nil, errors.New("读取时项目路径已变化")
	}
	return actual, nil
}

// Apply the same single-owner, single-link file checks as the private
// guest file handlers without resolving against the process home.
func openProjectFile(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	parent, leaf, err := copyParent(root, filepath.ToSlash(name), false)
	if err != nil {
		return nil, nil, err
	}
	defer parent.Close()
	st, err := parent.Lstat(leaf)
	if err != nil {
		return nil, nil, err
	}
	if !st.Mode().IsRegular() || !toolFileOwner(st) {
		return nil, nil, os.ErrPermission
	}
	f, err := parent.OpenFile(leaf, toolReadFlags, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !unchanged(st, info) || !toolFileOwner(info) || !toolFileHandleOK(f) {
		f.Close()
		return nil, nil, os.ErrPermission
	}
	return f, info, nil
}

// Changing a sibling changes directory timestamps on some systems, not
// the identity of the directory or the work that is going to be applied.
func sameProjectNode(before, after os.FileInfo) bool {
	if before == nil || after == nil {
		return before == nil && after == nil
	}
	if before.IsDir() {
		return after.IsDir() && before.Mode() == after.Mode() && os.SameFile(before, after)
	}
	return unchanged(before, after)
}

func projectDirInfo(root *os.Root, name string) (os.FileInfo, error) {
	st, err := projectStat(root, name)
	if err != nil {
		return nil, err
	}
	if st == nil || !st.IsDir() {
		return nil, errors.New("项目路径不是目录")
	}
	return st, nil
}

func beginView(root *os.Root, tx *projectTransaction) (*projectView, error) {
	if _, err := projectDirInfo(root, ".pc"); err != nil {
		return nil, err
	}
	state, err := projectDirInfo(root, stateDir)
	if err != nil {
		return nil, err
	}
	home, err := projectDirInfo(root, projectDir)
	if err != nil {
		return nil, err
	}
	meta, err := projectStat(root, tx.manifestFile)
	if err != nil {
		return nil, err
	}
	if meta != nil && (!meta.Mode().IsRegular() || meta.Size() > 128<<20) {
		return nil, errors.New("已保存的同步清单无效")
	}
	return &projectView{state: state, home: home, metadata: meta}, nil
}

func (v *projectView) ownsStage(root *os.Root, tx *projectTransaction) bool {
	if _, err := projectDirInfo(root, ".pc"); err != nil {
		return false
	}
	state, err := projectDirInfo(root, stateDir)
	if err != nil || !sameProjectNode(v.state, state) {
		return false
	}
	work, err := projectDirInfo(root, tx.stage)
	return err == nil && sameProjectNode(v.work, work)
}

func (v *projectView) anchored(root *os.Root, tx *projectTransaction) error {
	if _, err := projectDirInfo(root, ".pc"); err != nil {
		return err
	}
	for _, item := range []struct {
		name string
		info os.FileInfo
	}{
		{stateDir, v.state}, {projectDir, v.home}, {tx.stage, v.work}, {tx.manifestFile, v.metadata},
	} {
		now, err := projectStat(root, item.name)
		if err != nil || !sameProjectNode(item.info, now) {
			return projectChanged("项目目录或同步清单")
		}
	}
	return nil
}

// A case-insensitive lookup can return the guest's Result.txt for a request
// to create result.txt. Read only names in each affected parent once and
// retain only exact spellings from the manifests.
func (tx *projectTransaction) spellingCheck(root *os.Root) func(string) error {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		return func(string) error { return nil }
	}
	checked := map[string]bool{}
	exact := map[string]bool{}
	return func(p string) error {
		parent := path.Dir(p)
		dir := tx.target(parent)
		if p == "." {
			dir = projectDir
		}
		if !checked[dir] {
			f, err := root.Open(dir)
			if err != nil {
				return err
			}
			defer f.Close()
			for {
				names, err := f.Readdirnames(128)
				for _, name := range names {
					if p == "." {
						if name == tx.project {
							exact["."] = true
						}
						continue
					}
					key := path.Join(parent, name)
					if tx.entries[key].Kind != "" || tx.old[key].Kind != "" {
						exact[key] = true
					}
				}
				if err == io.EOF {
					break
				}
				if err != nil {
					return err
				}
			}
			checked[dir] = true
		}
		if !exact[p] {
			return projectChanged(p)
		}
		return nil
	}
}

// Inspect only names in the union of the two manifests. Walking the
// project here would read unrelated build results and editors' scratch files.
func (tx *projectTransaction) inspect(root *os.Root, view *projectView) error {
	current, err := projectStat(root, tx.dir())
	if err != nil {
		return err
	}
	if current != nil && !current.IsDir() {
		return errors.New("项目路径不是目录")
	}
	checkName := tx.spellingCheck(root)
	if current != nil {
		if err := checkName("."); err != nil {
			return err
		}
	}
	view.paths = map[string]os.FileInfo{".": current}
	tx.versions = make(map[string]projectVersion)
	tx.observed = manifest{}
	all := maps.Clone(tx.old)
	maps.Copy(all, tx.entries)
	var total int64
	for _, p := range slices.Sorted(maps.Keys(all)) {
		if _, err := filepath.Localize(p); err != nil {
			return err
		}
		parent := view.paths[path.Dir(p)]
		if parent == nil || !parent.IsDir() {
			continue
		}
		info, err := projectStat(root, tx.target(p))
		if err != nil {
			return err
		}
		if info == nil {
			continue
		}
		if err := checkName(p); err != nil {
			return err
		}
		if len(tx.observed) >= vmproto.MaxSyncEntries {
			return errors.New("同步项目超过条目上限")
		}
		if info.Mode().IsRegular() {
			if info.Size() < 0 || info.Size() > vmproto.MaxSyncFile {
				return errors.New("单个文件超过 2 GiB")
			}
			total += info.Size()
			if total > vmproto.MaxSyncTotal {
				return errors.New("同步总量超过 10 GiB")
			}
		}
		e, err := tx.inspectAt(root, p, info)
		if err != nil {
			return err
		}
		view.paths[p] = info
		tx.versions[p] = fileVersion(info)
		tx.observed[p] = e
	}
	return nil
}

func (tx *projectTransaction) inspectAt(root *os.Root, p string, info os.FileInfo) (entry, error) {
	name := tx.target(p)
	e := entry{Path: p, Kind: "dir"}
	switch {
	case info.IsDir():
	case info.Mode()&os.ModeSymlink != 0:
		target, err := root.Readlink(name)
		if err != nil {
			return entry{}, err
		}
		e.Kind, e.Target = "link", filepath.ToSlash(target)
	case info.Mode().IsRegular():
		f, before, err := openProjectFile(root, name)
		if err != nil {
			return entry{}, err
		}
		defer f.Close()
		if !unchanged(info, before) {
			return entry{}, projectChanged(p)
		}
		hash := &syncDigest{}
		n, err := io.Copy(hash, io.LimitReader(f, info.Size()+1))
		if err != nil {
			return entry{}, err
		}
		if n != info.Size() {
			return entry{}, projectChanged(p)
		}
		e.Kind, e.Hash, e.Size, e.Exec = "file", hash.digest(), n, info.Mode()&0111 != 0
		if hash.private && tx.entries[p].Hash == e.Hash {
			return entry{}, &vmproto.Error{Code: "sync_private_key", Msg: fmt.Sprintf("拒绝同步私钥 %q", p)}
		}
	default:
		return entry{}, errors.New("项目中存在不支持的文件类型")
	}
	if err := e.Validate(); err != nil {
		return entry{}, err
	}
	after, err := projectStat(root, name)
	if err != nil || !sameProjectNode(info, after) {
		return entry{}, projectChanged(p)
	}
	return e, nil
}

// Snapshot locally reusable bytes before telling the sender it can omit
// them. A later edit to the donor must neither block nor change the copy.
func (tx *projectTransaction) stageLocal(root *os.Root) (err error) {
	available := map[string]string{}
	for p, e := range tx.observed {
		if e.Kind == "file" {
			available[e.Hash] = p
		}
	}
	var staged []string
	defer func() {
		if err != nil {
			for _, name := range staged {
				_ = root.Remove(name)
			}
		}
	}()
	for _, p := range tx.writes {
		e := tx.entries[p]
		src, ok := available[e.Hash]
		if !ok || e.Kind != "file" {
			continue
		}
		if _, requested := tx.needs[e.Hash]; requested {
			continue
		}
		dst := filepath.Join(tx.stage, e.Hash)
		if err = copyChecked(root, tx.target(src), dst, e); err != nil {
			if errors.Is(err, errProjectContentChanged) {
				return &vmproto.Error{Code: "sync_changed", Msg: fmt.Sprintf("规划时 %q 又有变化", src)}
			}
			return err
		}
		staged = append(staged, dst)
		delete(available, e.Hash)
	}
	return nil
}

var errProjectContentChanged = errors.New("本地内容已变化")

func copyChecked(root *os.Root, src, dst string, e entry) error {
	in, info, err := openProjectFile(root, src)
	if err != nil {
		return err
	}
	defer in.Close()
	if info.Size() != e.Size {
		return errProjectContentChanged
	}
	perm := os.FileMode(0600)
	if e.Exec {
		perm = 0700
	}
	out, err := root.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	sum := &syncDigest{}
	n, err := io.Copy(io.MultiWriter(out, sum), io.LimitReader(in, e.Size+1))
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && sum.private {
		err = &vmproto.Error{Code: "sync_private_key", Msg: fmt.Sprintf("拒绝同步私钥 %q", e.Path)}
	}
	if err == nil && (n != e.Size || sum.digest() != e.Hash) {
		err = errProjectContentChanged
	}
	if err != nil {
		_ = root.Remove(dst)
	}
	return err
}

func (tx *projectTransaction) checkLink(e entry, tree manifest) error {
	return checkProjectLink(e, func(p string) (entry, error) { return tree[p], nil })
}

func checkProjectLink(e entry, lookup func(string) (entry, error)) error {
	target := strings.Split(path.Dir(e.Path)+"/"+e.Target, "/")
	var parts []string
	hops := 0
	for len(target) > 0 {
		name := target[0]
		target = target[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			if len(parts) == 0 {
				return fmt.Errorf("链接越出项目 %q", e.Path)
			}
			parts = parts[:len(parts)-1]
			continue
		}
		p := strings.Join(append(parts, name), "/")
		if len(p) > 4096 {
			return fmt.Errorf("链接过长 %q", e.Path)
		}
		next, err := lookup(p)
		if err != nil {
			return err
		}
		if next.Kind == "link" {
			hops++
			if hops > 40 {
				return fmt.Errorf("链接循环、层数过多或越出项目 %q", e.Path)
			}
			target = append(strings.Split(next.Target, "/"), target...)
		} else {
			parts = append(parts, name)
		}
	}
	return nil
}

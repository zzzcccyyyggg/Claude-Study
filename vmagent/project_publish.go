package vmagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A publication edits only planned paths. Saved originals live below
// work-<id>/previous until the new manifest is durable. dropProject never
// removes that directory when a rollback could not safely restore an item.
type projectEdit struct {
	path, saved    string
	old, installed os.FileInfo
}

type projectPublication struct {
	*projectTransaction
	root                            *os.Root
	view                            *projectView
	nodes                           map[string]os.FileInfo
	next, previous, pending, backup string
	edits                           []projectEdit
}

func (tx *projectTransaction) publication(root *os.Root, v *projectView) *projectPublication {
	return &projectPublication{projectTransaction: tx, root: root, view: v, nodes: maps.Clone(v.paths),
		next: filepath.Join(tx.stage, "next"), previous: filepath.Join(tx.stage, "previous"),
		pending: filepath.Join(tx.stage, "next.json")}
}

// Recheck each parent before inspecting the leaf. A missing or non-directory
// parent can be intentional while a file is being replaced with a directory.
func (c *projectPublication) current(p string) error {
	base, err := projectDirInfo(c.root, projectDir)
	if err != nil || !sameProjectNode(c.view.home, base) {
		return projectChanged(p)
	}
	cur := "."
	rest := p
	for {
		now, err := projectStat(c.root, c.target(cur))
		if err != nil || !sameProjectNode(c.nodes[cur], now) {
			return projectChanged(p)
		}
		if cur == p {
			return nil
		}
		if now == nil || !now.IsDir() {
			if c.nodes[p] == nil {
				return nil
			}
			return projectChanged(p)
		}
		part, tail, _ := strings.Cut(rest, "/")
		cur, rest = path.Join(cur, part), tail
	}
}

func (c *projectPublication) checkTargets() error {
	if err := c.view.anchored(c.root, c.projectTransaction); err != nil {
		return err
	}
	if err := c.current("."); err != nil {
		return err
	}
	checkName := c.spellingCheck(c.root)
	if c.nodes["."] != nil {
		if err := checkName("."); err != nil {
			return err
		}
	}
	for _, paths := range [][]string{c.removes, c.writes} {
		for _, p := range paths {
			if err := c.current(p); err != nil {
				return err
			}
			for name := p; name != "."; name = path.Dir(name) {
				if c.nodes[name] != nil {
					if err := checkName(name); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// Include actual disk links along the proposed link's route. Unrelated
// files, directories and their descendants are never inventoried.
func (c *projectPublication) linkOK(e entry, proposed bool) error {
	if filepath.VolumeName(e.Target) != "" || strings.Contains(e.Target, "\\") {
		return fmt.Errorf("无效项目链接 %q", e.Path)
	}
	return checkProjectLink(e, func(p string) (entry, error) {
		if proposed {
			if want, ok := c.entries[p]; ok {
				if c.observed[p] != want {
					return want, nil
				}
			} else if _, deleted := c.old[p]; deleted {
				return entry{}, nil
			}
		}
		if _, err := filepath.Localize(p); err != nil {
			return entry{}, err
		}
		parent, name, err := copyParent(c.root, filepath.ToSlash(c.target(p)), false)
		if os.IsNotExist(err) {
			return entry{}, nil
		}
		if err != nil {
			return entry{}, err
		}
		defer parent.Close()
		st, err := parent.Lstat(name)
		if os.IsNotExist(err) {
			return entry{}, nil
		}
		if err != nil {
			return entry{}, err
		}
		if st.Mode()&os.ModeSymlink == 0 {
			return entry{}, nil
		}
		dst, err := parent.Readlink(name)
		if err != nil {
			return entry{}, err
		}
		target := entry{Path: p, Kind: "link", Target: filepath.ToSlash(dst)}
		if err := target.Validate(); err != nil {
			return entry{}, err
		}
		return target, nil
	})
}

func (c *projectPublication) prepare(now time.Time) error {
	if err := c.checkTargets(); err != nil {
		return err
	}
	if err := c.root.Mkdir(c.next, 0700); err != nil {
		return err
	}
	for _, p := range c.writes {
		e := c.entries[p]
		switch e.Kind {
		case "file":
			name := filepath.Join(c.next, filepath.FromSlash(p))
			if err := c.root.MkdirAll(filepath.Dir(name), 0700); err != nil {
				return err
			}
			if err := copyChecked(c.root, filepath.Join(c.stage, e.Hash), name, e); err != nil {
				return fmt.Errorf("写入 %q: %w", p, err)
			}
		case "link":
			if err := c.linkOK(e, true); err != nil {
				return err
			}
		}
	}
	for _, item := range c.items {
		if item.Kind != "backup" {
			continue
		}
		if c.backup == "" {
			dir := filepath.Join(stateDir, "盖掉之前")
			if err := c.root.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
				return err
			}
			if _, err := projectDirInfo(c.root, dir); err != nil {
				return err
			}
			backup := filepath.Join(dir, now.UTC().Format("20060102T150405Z")+"-"+c.id)
			if err := c.root.Mkdir(backup, 0700); err != nil {
				return err
			}
			c.backup = backup
			break
		}
	}
	data, err := json.Marshal(c.entries)
	if err != nil {
		return err
	}
	if len(data) > 128<<20 {
		return errors.New("已保存的同步清单超过上限")
	}
	out, err := c.root.OpenFile(c.pending, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = out.Write(data)
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = c.checkTargets(); err != nil {
		return err
	}
	return c.root.Mkdir(c.previous, 0700)
}

func emptyProjectDir(root *os.Root, name string) (bool, error) {
	d, err := root.Open(name)
	if err != nil {
		return false, err
	}
	defer d.Close()
	_, err = d.Readdirnames(1)
	if err == io.EOF {
		return true, nil
	}
	return false, err
}

// A rename can change ctime. Check identity and the original contents
// again after taking custody, before ever replacing a user's edit.
func (c *projectPublication) save(m *projectEdit, old os.FileInfo) error {
	p := m.path
	prev := c.observed[p]
	base := c.previous
	if prev.Kind != "dir" && prev != c.old[p] {
		if c.backup == "" {
			return errors.New("缺少同步备份目录")
		}
		base = c.backup
	}
	// Keep each saved file at its original relative name. Empty directories
	// use a separate area so children can be removed before their parent.
	if base == c.previous {
		kind := "files"
		if old.IsDir() {
			kind = "dirs"
			p = fmt.Sprint(len(c.edits))
		}
		base = filepath.Join(base, kind)
	}
	dest := filepath.Join(base, filepath.FromSlash(p))
	parent, leaf, err := copyParent(c.root, filepath.ToSlash(dest), true)
	if err != nil {
		return err
	}
	defer parent.Close()
	if _, err = parent.Lstat(leaf); !os.IsNotExist(err) {
		return projectChanged(m.path)
	}
	if err = c.current(m.path); err != nil {
		return err
	}
	if old.Mode().IsRegular() {
		src, info, e := openProjectFile(c.root, c.target(m.path))
		if e != nil {
			return projectChanged(m.path)
		}
		src.Close()
		if !unchanged(old, info) {
			return projectChanged(m.path)
		}
	}
	if err = c.root.Rename(c.target(m.path), dest); err != nil {
		return err
	}
	m.saved = dest
	c.nodes[m.path] = nil
	m.old, err = projectStat(c.root, dest)
	if err != nil || m.old == nil || !os.SameFile(old, m.old) || old.Mode() != m.old.Mode() ||
		!old.IsDir() && (old.Size() != m.old.Size() || !old.ModTime().Equal(m.old.ModTime())) {
		return projectChanged(m.path)
	}
	if old.IsDir() {
		empty, err := emptyProjectDir(c.root, dest)
		if err != nil || !empty {
			return projectChanged(m.path)
		}
		return nil
	}
	if prev.Kind == "link" {
		target, err := c.root.Readlink(dest)
		if err != nil || filepath.ToSlash(target) != prev.Target {
			return projectChanged(m.path)
		}
	} else if err := verifyProjectContent(c.root, dest, prev); err != nil {
		return projectChanged(m.path)
	}
	return nil
}

func verifyProjectContent(root *os.Root, name string, e entry) error {
	src, info, err := openProjectFile(root, name)
	if err != nil {
		return err
	}
	defer src.Close()
	sum := &syncDigest{}
	n, err := io.Copy(sum, io.LimitReader(src, e.Size+1))
	if err != nil {
		return err
	}
	after, err := projectStat(root, name)
	if err != nil || !unchanged(info, after) || n != e.Size || sum.digest() != e.Hash {
		return projectChanged(e.Path)
	}
	return nil
}

func (c *projectPublication) apply(p string, e entry) error {
	if err := c.current(p); err != nil {
		return err
	}
	old := c.nodes[p]
	if old != nil && old.IsDir() {
		empty, err := emptyProjectDir(c.root, c.target(p))
		if err != nil {
			return err
		}
		if !empty {
			if e.Kind == "" {
				// The directory no longer belongs to the manifest but still
				// contains work created in the guest.
				return nil
			}
			return projectChanged(p)
		}
	}
	c.edits = append(c.edits, projectEdit{path: p})
	m := &c.edits[len(c.edits)-1]
	if old != nil {
		if err := c.save(m, old); err != nil {
			return err
		}
	}
	if e.Kind == "" {
		return nil
	}
	if err := c.current(p); err != nil {
		return err
	}
	name := c.target(p)
	var err error
	var prepared os.FileInfo
	switch e.Kind {
	case "file":
		// Linking is exclusive. A racing creator cannot be overwritten.
		src := filepath.Join(c.next, filepath.FromSlash(p))
		prepared, err = projectStat(c.root, src)
		if err != nil || prepared == nil || !prepared.Mode().IsRegular() {
			return projectChanged(p)
		}
		if err = c.root.Link(src, name); err == nil {
			// Drop the private name before recording the installed version.
			err = c.root.Remove(src)
		}
	case "dir":
		err = c.root.Mkdir(name, 0700)
	case "link":
		err = c.root.Symlink(filepath.FromSlash(e.Target), name)
	default:
		return errors.New("未知文件类型")
	}
	if err != nil {
		return err
	}
	now, err := projectStat(c.root, name)
	if err != nil || now == nil || prepared != nil && !os.SameFile(prepared, now) ||
		e.Kind == "dir" && !now.IsDir() || e.Kind == "link" && now.Mode()&os.ModeSymlink == 0 {
		return projectChanged(p)
	}
	m.installed, c.nodes[p] = now, now
	return nil
}

// Refuse to erase a third-party replacement, even when rolling back. A
// preserved previous/ directory prevents abort, expiry or Close from erasing
// the remaining originals.
func (c *projectPublication) restore(m projectEdit) error {
	if m.installed == nil && m.saved == "" {
		return nil
	}
	if err := c.current(m.path); err != nil {
		return err
	}
	name := c.target(m.path)
	if m.installed != nil {
		if m.installed.Mode().IsRegular() {
			if err := verifyProjectContent(c.root, name, c.entries[m.path]); err != nil {
				return err
			}
		}
		if err := c.current(m.path); err != nil {
			return err
		}
		if err := c.root.Remove(name); err != nil {
			return err
		}
		c.nodes[m.path] = nil
	}
	if m.saved == "" {
		return nil
	}
	if err := c.current(m.path); err != nil {
		return err
	}
	st, err := projectStat(c.root, m.saved)
	if err != nil || st == nil || m.old == nil || !os.SameFile(st, m.old) {
		return projectChanged(m.path)
	}
	if st.IsDir() {
		if err = c.root.Rename(m.saved, name); err != nil {
			return err
		}
	} else {
		if err = c.root.Link(m.saved, name); err != nil {
			return err
		}
		if err = c.root.Remove(m.saved); err != nil {
			return err
		}
	}
	c.nodes[m.path], err = projectStat(c.root, name)
	return err
}

func (c *projectPublication) cleanup(committed bool) {
	// Never recursively discard a user directory. Retain any original
	// that has changed again after it was moved to the rollback area.
	for _, m := range c.edits {
		if m.saved == "" {
			continue
		}
		inBackup := c.backup != "" && strings.HasPrefix(m.saved, c.backup+string(filepath.Separator))
		if committed {
			if inBackup {
				continue
			}
			st, err := projectStat(c.root, m.saved)
			if err != nil || st == nil || !sameProjectNode(st, m.old) {
				continue
			}
			if err = c.root.Remove(m.saved); err != nil {
				continue
			}
		}
		base := c.previous
		if inBackup {
			base = c.backup
		}
		for parent := filepath.Dir(m.saved); parent != base && strings.HasPrefix(parent, base+string(filepath.Separator)); parent = filepath.Dir(parent) {
			if err := c.root.Remove(parent); err != nil {
				break
			}
		}
	}
	if !committed && c.backup != "" {
		_ = c.root.Remove(c.backup)
	}
	_ = c.root.Remove(c.previous)
}

func (c *projectPublication) rollback() error {
	var failed error
	for i := len(c.edits) - 1; i >= 0; i-- {
		if err := c.restore(c.edits[i]); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	if failed != nil {
		return fmt.Errorf("保留未恢复的项目文件 %s: %w", c.previous, failed)
	}
	c.cleanup(false)
	return nil
}

func (c *projectPublication) finish() error {
	if err := c.checkTargets(); err != nil {
		return err
	}
	for _, change := range c.edits {
		if change.saved == "" {
			continue
		}
		st, err := projectStat(c.root, change.saved)
		if err != nil || st == nil || !sameProjectNode(change.old, st) {
			return projectChanged(change.path)
		}
		if st.IsDir() {
			if empty, err := emptyProjectDir(c.root, change.saved); err != nil || !empty {
				return projectChanged(change.path)
			}
		}
	}
	for _, p := range c.writes {
		switch e := c.entries[p]; e.Kind {
		case "file":
			if err := verifyProjectContent(c.root, c.target(p), e); err != nil {
				return projectChanged(p)
			}
		case "link":
			if err := c.linkOK(e, false); err != nil {
				return err
			}
		}
	}
	if err := c.checkTargets(); err != nil {
		return err
	}
	if c.view.metadata == nil {
		return c.root.Link(c.pending, c.manifestFile)
	}
	return c.root.Rename(c.pending, c.manifestFile)
}

func (tx *projectTransaction) commit(root *os.Root, view *projectView, now time.Time) (err error) {
	c := tx.publication(root, view)
	// The project root is not a manifest item. A guest may have created
	// it for an unrelated file during the first transfer.
	if c.nodes["."] == nil {
		if st, e := projectStat(root, tx.dir()); e == nil && st != nil && st.IsDir() {
			c.nodes["."] = st
		}
	}
	if len(tx.writes) == 0 && len(tx.removes) == 0 && view.metadata != nil && view.paths["."] != nil && maps.Equal(tx.old, tx.entries) {
		return c.checkTargets()
	}
	if err = c.prepare(now); err != nil {
		if c.backup != "" {
			_ = root.Remove(c.backup)
		}
		return err
	}
	defer func() {
		if err != nil {
			if rollback := c.rollback(); rollback != nil {
				err = errors.Join(err, rollback)
			}
			return
		}
		c.cleanup(true)
	}()
	if c.nodes["."] == nil {
		if err = c.apply(".", entry{Kind: "dir"}); err != nil {
			return err
		}
	}
	for _, p := range slices.Backward(tx.removes) {
		if err = c.apply(p, entry{}); err != nil {
			return err
		}
	}
	for _, p := range tx.writes {
		if err = c.apply(p, tx.entries[p]); err != nil {
			return err
		}
	}
	if err = c.finish(); err != nil {
		return err
	}
	if c.backup != "" {
		tx.backupDir = "/home/dev/" + filepath.ToSlash(c.backup)
	}
	return nil
}

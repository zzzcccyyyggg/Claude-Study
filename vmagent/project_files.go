package vmagent

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"wscompute/vmproto"
)

func (tx *projectTransaction) dir() string { return filepath.Join(projectDir, tx.project) }

// Inventory the dedicated replay project. No directory symlinks are followed.
func (tx *projectTransaction) inspect(root *os.Root) (manifest, error) {
	out := manifest{}
	versions := make(map[string]projectVersion)
	st, err := root.Lstat(tx.dir())
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, errors.New("项目路径不是目录")
	}
	r, err := root.OpenRoot(tx.dir())
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var total int64
	err = fs.WalkDir(r.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		e := entry{Path: p, Kind: "dir"}
		if err = e.Validate(); err != nil {
			return err
		}
		name, err := filepath.Localize(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		before := fileVersion(info)
		switch {
		case info.IsDir():
		case info.Mode()&os.ModeSymlink != 0:
			target, err := r.Readlink(name)
			if err != nil {
				return err
			}
			e.Kind = "link"
			e.Target = filepath.ToSlash(target)
		case info.Mode().IsRegular():
			if info.Size() > vmproto.MaxSyncFile {
				return errors.New("单个文件超过 2 GiB")
			}
			total += info.Size()
			if total > vmproto.MaxSyncTotal {
				return errors.New("同步总量超过 10 GiB")
			}
			file, err := r.Open(name)
			if err != nil {
				return err
			}
			defer file.Close()
			hash := &syncDigest{}
			n, err := io.Copy(hash, io.LimitReader(file, info.Size()+1))
			if err != nil {
				return err
			}
			if n != info.Size() {
				return errors.New("读取时文件大小变化")
			}
			e.Kind = "file"
			e.Hash = hash.digest()
			if hash.private && tx.entries[p].Hash == e.Hash {
				return &vmproto.Error{Code: "sync_private_key", Msg: fmt.Sprintf("拒绝同步私钥 %q", p)}
			}
			e.Size = n
			e.Exec = info.Mode()&0111 != 0
		default:
			return errors.New("项目中存在不支持的文件类型")
		}
		if len(out) >= vmproto.MaxSyncEntries {
			return errors.New("同步项目超过条目上限")
		}
		if err = e.Validate(); err != nil {
			return err
		}
		after, err := versionAt(r, name)
		if err != nil {
			return err
		}
		if after != before {
			return fmt.Errorf("读取时 %q 发生变化", p)
		}
		if tx.planned && tx.versions[p] != after {
			return fmt.Errorf("规划后 %q 又有变化，请重新同步", p)
		}
		versions[p] = after
		out[p] = e
		return nil
	})
	if err == nil && !tx.planned {
		tx.versions = versions
	}
	return out, err
}

func (tx *projectTransaction) checkLink(e entry, tree manifest) error {
	// Resolve link components against the proposed manifest before materializing them.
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
		next := tree[p]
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

func copyChecked(root *os.Root, src, dst string, e entry) error {
	in, err := root.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	perm := os.FileMode(0600)
	if e.Exec {
		perm = 0700
	}
	out, err := root.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, sum), io.LimitReader(in, e.Size+1))
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if n != e.Size || fmt.Sprintf("%x", sum.Sum(nil)) != e.Hash {
		return errors.New("本地内容已变化")
	}
	return nil
}

func (tx *projectTransaction) apply(root *os.Root, where string, tree manifest) error {
	content := map[string]string{}
	for p, e := range tx.observed {
		if e.Kind == "file" {
			content[e.Hash] = filepath.Join(tx.dir(), filepath.FromSlash(p))
		}
	}
	if err := root.Mkdir(where, 0700); err != nil {
		return err
	}
	for _, p := range slices.Sorted(maps.Keys(tree)) {
		e := tree[p]
		local, err := filepath.Localize(p)
		if err != nil {
			return err
		}
		target := filepath.Join(where, local)
		if err = root.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		switch e.Kind {
		case "dir":
			if err = root.MkdirAll(target, 0700); err != nil {
				return err
			}
		case "file":
			src, ok := content[e.Hash]
			if !ok {
				src = filepath.Join(tx.stage, e.Hash)
			}
			if err = copyChecked(root, src, target, e); err != nil {
				return fmt.Errorf("写入 %q: %w", p, err)
			}
		case "link":
			if err = tx.checkLink(e, tree); err != nil {
				return err
			}
			if filepath.VolumeName(e.Target) != "" || strings.Contains(e.Target, "\\") {
				return errors.New("invalid link")
			}
			if err = root.Symlink(filepath.FromSlash(e.Target), target); err != nil {
				return err
			}
		}
	}
	return nil
}

func (tx *projectTransaction) commit(root *os.Root, now time.Time) error {
	if err := tx.ensureCurrent(root); err != nil {
		return err
	}
	final := maps.Clone(tx.observed)
	backup := manifest{}
	for p := range tx.old {
		if _, ok := tx.entries[p]; !ok {
			delete(final, p)
		}
	}
	maps.Copy(final, tx.entries)
	// Keep files created outside sync, even if a tracked parent was removed.
	for p := range final {
		for parent := path.Dir(p); parent != "."; parent = path.Dir(parent) {
			e, exists := final[parent]
			if exists && e.Kind != "dir" {
				return fmt.Errorf("清单目录冲突 %q", parent)
			}
			if !exists {
				final[parent] = entry{Path: parent, Kind: "dir"}
			}
		}
	}
	for _, item := range tx.items {
		if item.Kind == "backup" {
			backup[item.Value] = tx.observed[item.Value]
		}
	}
	if len(tx.writes) == 0 && len(tx.removes) == 0 && maps.Equal(tx.old, tx.entries) && len(tx.entries) > 0 {
		return nil
	}
	next := filepath.Join(tx.stage, "next")
	saved := filepath.Join(tx.stage, "previous")
	pending := filepath.Join(tx.stage, "next.json")
	if err := tx.apply(root, next, final); err != nil {
		return err
	}
	data, err := json.Marshal(tx.entries)
	if err != nil {
		return err
	}
	if err = root.WriteFile(pending, data, 0600); err != nil {
		return err
	}
	if len(backup) != 0 {
		dir := filepath.Join(stateDir, "盖掉之前")
		if err = root.MkdirAll(dir, 0700); err != nil {
			return err
		}
		name := filepath.Join(dir, now.UTC().Format("20060102T150405Z")+"-"+tx.id)
		if err = tx.apply(root, name, backup); err != nil {
			return err
		}
		tx.backupDir = "/home/dev/" + filepath.ToSlash(name)
	}
	if err = tx.ensureCurrent(root); err != nil {
		return err
	}
	if err = root.Rename(tx.dir(), saved); err != nil && !os.IsNotExist(err) {
		return err
	}
	hadOld := err == nil
	restore := func(reason error) error {
		if hadOld {
			if e := root.Rename(saved, tx.dir()); e != nil {
				return errors.Join(reason, fmt.Errorf("保留旧项目 %s: %w", saved, e))
			}
		}
		return reason
	}
	if err = root.Rename(next, tx.dir()); err != nil {
		return restore(err)
	}
	if err = root.Rename(pending, tx.manifestFile); err != nil {
		if e := root.Rename(tx.dir(), next); e != nil {
			return errors.Join(err, e)
		}
		return restore(err)
	}
	// The manifest has moved as well. The working directory can now be discarded.
	if hadOld {
		_ = root.RemoveAll(saved)
	}
	return nil
}

package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Keep the destination directory open. Never resolve a remote tree below
// a symlink or junction, or truncate the destination before checking it.
type transferDestination struct {
	dir     *os.Root
	leaf    string
	initial os.FileInfo
	free    int64
}

func realDir(name string, create bool) (*os.Root, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	volume := filepath.VolumeName(abs)
	if strings.HasPrefix(volume, `\\`) {
		return nil, errors.New("请选择本地目录")
	}
	base := volume + string(filepath.Separator)
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(abs, base), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		info, e := root.Lstat(part)
		if create && os.IsNotExist(e) {
			if e = root.Mkdir(part, 0700); e != nil && !os.IsExist(e) {
				root.Close()
				return nil, e
			}
			info, e = root.Lstat(part)
		}
		if e != nil {
			root.Close()
			return nil, e
		}
		if !info.IsDir() || transferLink(info) {
			root.Close()
			return nil, errors.New("本地目录包含链接或非目录项")
		}
		child, e := root.OpenRoot(part)
		root.Close()
		if e != nil {
			return nil, e
		}
		current, e := child.Stat(".")
		if e != nil || !os.SameFile(info, current) {
			child.Close()
			return nil, errors.New("本地目录已变化")
		}
		root = child
	}
	return root, nil
}

func localDestination(name string, force bool) (*transferDestination, error) {
	path, err := localFilePath(name)
	if err != nil {
		return nil, err
	}
	leaf := filepath.Base(path)
	if leaf == "" || leaf == "." || leaf == ".." || strings.ContainsAny(leaf, "/\\:\x00") {
		return nil, errors.New("本地目标文件名无效")
	}
	dir, err := realDir(filepath.Dir(path), false)
	if err != nil {
		return nil, err
	}
	d := &transferDestination{dir: dir, leaf: leaf}
	info, err := dir.Lstat(leaf)
	if err == nil {
		if !force {
			dir.Close()
			return nil, errors.New("本地目标已存在，请加 --force")
		}
		if !info.Mode().IsRegular() || transferLink(info) {
			dir.Close()
			return nil, errors.New("本地目标不是普通文件")
		}
		d.initial = info
	} else if !os.IsNotExist(err) {
		dir.Close()
		return nil, err
	}
	free, err := transferFree(dir.Name())
	if err != nil {
		dir.Close()
		return nil, err
	}
	d.free = max(free-(200<<20), 1)
	return d, nil
}

func (d *transferDestination) temp() (*os.File, string, error) {
	name := ".pc-" + rand.Text() + ".tmp"
	f, e := d.dir.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	return f, name, e
}

func (d *transferDestination) matches(name string, info os.FileInfo) bool {
	now, err := d.dir.Lstat(name)
	return err == nil && info != nil && !transferLink(now) && now.Mode().IsRegular() && os.SameFile(info, now) &&
		info.Size() == now.Size() && info.ModTime().Equal(now.ModTime())
}

func (d *transferDestination) removeIfSame(name string, info os.FileInfo) error {
	if !d.matches(name, info) {
		return errors.New("本地临时文件已变化")
	}
	return d.dir.Remove(name)
}

// When the user did not approve replacement, Link is an atomic no-replace
// publish, including if another process creates the name after the preflight.
func (d *transferDestination) publish(tmp string, info os.FileInfo, target string, old os.FileInfo) error {
	if !d.matches(tmp, info) {
		return errors.New("本地临时文件已变化")
	}
	if old != nil {
		if !d.matches(target, old) {
			return errors.New("本地目标在传输期间发生了变化")
		}
		return d.dir.Rename(tmp, target)
	}
	if err := d.dir.Link(tmp, target); err != nil {
		return err
	}
	return d.removeIfSame(tmp, info)
}

func (d *transferDestination) writeBytes(target string, old os.FileInfo, data []byte) (os.FileInfo, error) {
	f, tmp, err := d.temp()
	if err != nil {
		return nil, err
	}
	n, err := f.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = f.Sync()
	}
	info, se := f.Stat()
	err = errors.Join(err, se, f.Close())
	if err == nil {
		err = d.publish(tmp, info, target, old)
	}
	if err != nil {
		if info != nil {
			_ = d.removeIfSame(tmp, info)
		}
		return nil, err
	}
	if !d.matches(target, info) {
		return nil, fmt.Errorf("本地文件 %s 已被替换", pcDisplay(target, 90))
	}
	return info, nil
}

package hostinstall

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

var errLayout = errors.New("hostinstall: invalid filesystem layout")

// QuarantineError identifies a verified image that was detached from its
// published path but could not yet be fully removed. The path is returned so
// an operator can inspect the remaining files and retry after fixing the
// cause. Unwrap keeps errors.Is useful for cancellation and filesystem errors.
type QuarantineError struct {
	Path string
	Err  error
}

func (e *QuarantineError) Error() string {
	if e == nil {
		return "hostinstall: removal paused"
	}
	return fmt.Sprintf("hostinstall: removal paused at %s: %v", e.Path, e.Err)
}

func (e *QuarantineError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Reject untrusted staging parents. A root-owned sticky ancestor such as /tmp
// is fine, but the immediate parent itself must be private to root for writes.
func (p *Plan) validate(dest string) error {
	if os.Geteuid() != 0 || !filepath.IsAbs(dest) || filepath.Clean(dest) != dest || dest == "/" || len(p.Entries) == 0 {
		return errLayout
	}
	parent := filepath.Dir(dest)
	for cur := parent; ; cur = filepath.Dir(cur) {
		st, err := os.Lstat(cur)
		if err != nil {
			return err
		}
		if !st.IsDir() || st.Sys().(*syscall.Stat_t).Uid != 0 ||
			(st.Mode().Perm()&0022 != 0 && (cur == parent || st.Mode()&os.ModeSticky == 0)) {
			return errLayout
		}
		if cur == "/" {
			break
		}
	}
	dirs := map[string]bool{".": true}
	last := ""
	for _, e := range p.Entries {
		mode, err := strconv.ParseUint(e.Mode, 8, 9)
		if err != nil || len(e.Mode) != 4 || mode < 0400 || e.Path <= last || e.Path == "." ||
			!fs.ValidPath(e.Path) || strings.ContainsAny(e.Path, "\\\x00") || !dirs[path.Dir(e.Path)] ||
			e.UID < 0 || e.GID < 0 || uint64(e.UID) >= 1<<32-1 || uint64(e.GID) >= 1<<32-1 {
			return errLayout
		}
		if e.Kind == "dir" {
			dirs[e.Path] = true
		} else if e.Kind != "file" {
			return errLayout
		}
		last = e.Path
	}
	return nil
}

// Install writes only to a fresh, initially inaccessible sibling tree. Finish
// the data before applying permissions, then check the entire tree before rename.
func (p *Plan) Install(ctx context.Context, dest string) error {
	if err := p.validate(dest); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	vacant := func() error {
		_, err := os.Lstat(dest)
		if err == nil {
			return fs.ErrExist
		}
		if !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := vacant(); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".station-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	stage := filepath.Join(tmp, "root")
	if err = os.Mkdir(stage, 0700); err != nil {
		return err
	}
	for _, e := range p.Entries {
		if err = ctx.Err(); err != nil {
			return err
		}
		file := filepath.Join(stage, e.Path)
		if e.Kind == "dir" {
			err = os.Mkdir(file, 0700)
		} else {
			var f *os.File
			f, err = os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err == nil {
				_, err = f.Write(e.data)
				err = errors.Join(err, f.Close())
			}
		}
		if err != nil {
			return err
		}
	}
	for i := len(p.Entries) - 1; i >= 0; i-- {
		if err = ctx.Err(); err != nil {
			return err
		}
		e := p.Entries[i]
		file := filepath.Join(stage, e.Path)
		if err = os.Chown(file, e.UID, e.GID); err != nil {
			return err
		}
		mode, _ := strconv.ParseUint(e.Mode, 8, 9)
		if e.SharedWith != 0 {
			mode &= 0700
		}
		if err = os.Chmod(file, os.FileMode(mode)); err != nil {
			return err
		}
		if e.SharedWith != 0 {
			if err = setSharedACL(file, e.UID, e.SharedWith, e.Kind == "dir"); err != nil {
				return fmt.Errorf("%s: %w", e.Path, err)
			}
		}
	}
	if err = os.Chown(stage, 0, 0); err != nil {
		return err
	}
	if err = os.Chmod(stage, 0755); err != nil {
		return err
	}
	if err = p.verifyTree(ctx, stage); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = vacant(); err != nil {
		return err
	}
	return os.Rename(stage, dest)
}

// Verify compares the newly installed tree to its validated export. It does
// not try to repair an existing filesystem or import changes made at runtime.
func (p *Plan) Verify(ctx context.Context, dest string) error {
	if err := p.validate(dest); err != nil {
		return err
	}
	return p.verifyTree(ctx, dest)
}

// RepairPermissions restores only ownership, mode bits and the expected
// POSIX ACLs. It first checks the complete tree shape and every regular-file
// byte against the export. New files, links, missing entries and changed file
// contents are refused and are never overwritten.
func (p *Plan) RepairPermissions(ctx context.Context, dest string) error {
	if err := p.validate(dest); err != nil {
		return err
	}
	if err := p.verifyContentTree(ctx, dest); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for i := len(p.Entries) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := p.Entries[i]
		mode, err := strconv.ParseUint(e.Mode, 8, 9)
		if err != nil {
			return errLayout
		}
		if e.SharedWith != 0 {
			mode &= 0700
		}
		if err := repairPermissions(filepath.Join(dest, e.Path), e.UID, e.GID, os.FileMode(mode), e.SharedWith, e.Kind == "dir"); err != nil {
			return fmt.Errorf("%s: %w", e.Path, err)
		}
	}
	if err := repairPermissions(dest, 0, 0, 0755, 0, true); err != nil {
		return fmt.Errorf(".: %w", err)
	}
	return p.verifyTree(ctx, dest)
}

// Upgrade verifies the published image against the previous export, builds
// the new image beside it, and swaps the two paths atomically. The old image
// stays in a private quarantine until the new tree has been verified. If the
// new tree cannot be published or verified, the previous path is restored.
// This operation is limited to static images. It does not migrate live files,
// accounts, mounts or services.
func (p *Plan) Upgrade(ctx context.Context, previous *Plan, dest string) error {
	if previous == nil {
		return errLayout
	}
	if err := p.validate(dest); err != nil {
		return err
	}
	if err := previous.validate(dest); err != nil {
		return err
	}
	if err := previous.verifyTree(ctx, dest); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	parent := filepath.Dir(dest)
	stage, err := os.MkdirTemp(parent, ".station-upgrade-")
	if err != nil {
		return err
	}
	if err = os.Remove(stage); err != nil {
		_ = os.RemoveAll(stage)
		return err
	}
	stageLive := true
	defer func() {
		if stageLive {
			_ = os.RemoveAll(stage)
		}
	}()
	if err = p.Install(ctx, stage); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	backup, err := os.MkdirTemp(parent, ".station-rollback-")
	if err != nil {
		return err
	}
	if err = os.Remove(backup); err != nil {
		_ = os.RemoveAll(backup)
		return err
	}
	if err = os.Rename(dest, backup); err != nil {
		return err
	}
	rollback := func(cause error) error {
		_ = os.RemoveAll(dest)
		if restore := os.Rename(backup, dest); restore != nil {
			return errors.Join(cause, fmt.Errorf("hostinstall: rollback failed: %w", restore))
		}
		return cause
	}
	if err = os.Rename(stage, dest); err != nil {
		return rollback(err)
	}
	stageLive = false
	if err = p.Verify(context.Background(), dest); err != nil {
		return rollback(err)
	}
	if err = os.RemoveAll(backup); err != nil {
		return fmt.Errorf("hostinstall: remove rollback image: %w", err)
	}
	return nil
}

// Remove deletes a static image only after it still matches the export. This
// is intended for a freshly installed disposable image. A changed or
// partially populated tree is left untouched so an operator can inspect it.
func (p *Plan) Remove(ctx context.Context, dest string) error {
	if err := p.validate(dest); err != nil {
		return err
	}
	if err := p.verifyTree(ctx, dest); err != nil {
		return err
	}
	// Detach the verified image before deleting anything. This keeps the
	// published path untouched if cancellation or a later filesystem error
	// occurs. The quarantine directory is deliberately left for inspection on
	// failure and is removed only after the complete tree is gone.
	quarantine, err := os.MkdirTemp(filepath.Dir(dest), ".station-remove-")
	if err != nil {
		return err
	}
	if err = os.Remove(quarantine); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.Rename(dest, quarantine); err != nil {
		return err
	}
	return p.removeQuarantine(ctx, quarantine)
}

// ResumeRemove re-verifies a detached removal quarantine and finishes deleting
// it. Only paths created by Remove are accepted. A failed verification or
// deletion leaves the quarantine untouched for another inspection or retry.
func (p *Plan) ResumeRemove(ctx context.Context, quarantine string) error {
	if base := filepath.Base(quarantine); !strings.HasPrefix(base, ".station-remove-") {
		return errLayout
	}
	if err := p.validate(quarantine); err != nil {
		return err
	}
	return p.removeQuarantine(ctx, quarantine)
}

func (p *Plan) removeQuarantine(ctx context.Context, quarantine string) error {
	if err := p.verifyTree(ctx, quarantine); err != nil {
		return err
	}
	if err := removeEntries(ctx, quarantine, p.Entries, os.Remove); err != nil {
		return &QuarantineError{Path: quarantine, Err: err}
	}
	return nil
}

// removeEntries keeps a cancelled removal in quarantine. The callback is
// injected so the cancellation boundary can be tested without mutating a
// host filesystem. A live host caller can inspect the quarantine after a
// cancellation or deletion error and retry only after re-verification.
func removeEntries(ctx context.Context, root string, entries []Entry, remove func(string) error) error {
	for i := len(entries) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := remove(filepath.Join(root, entries[i].Path)); err != nil {
			return err
		}
	}
	return remove(root)
}

func (p *Plan) verifyTree(ctx context.Context, dest string) error {
	return p.verifyTreeMode(ctx, dest, true)
}

func (p *Plan) verifyContentTree(ctx context.Context, dest string) error {
	return p.verifyTreeMode(ctx, dest, false)
}

func (p *Plan) verifyTreeMode(ctx context.Context, dest string, metadata bool) error {
	children := map[string][]Entry{}
	for _, e := range p.Entries {
		dir := path.Dir(e.Path)
		children[dir] = append(children[dir], e)
	}
	root := Entry{Path: ".", Kind: "dir", Mode: "0755"}
	return checkEntry(ctx, dest, -1, root, children, metadata)
}

// Open children relative to their verified parent descriptors. Directory
// counts plus individually checked names detect both omissions and additions.
func checkEntry(ctx context.Context, dest string, parent int, e Entry, children map[string][]Entry, metadata bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	flags := syscall.O_RDONLY | syscall.O_CLOEXEC | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_NOCTTY
	directory := e.Kind == "dir"
	if directory {
		flags |= syscall.O_DIRECTORY
	}
	var fd int
	var err error
	if parent < 0 {
		fd, err = syscall.Open(dest, flags, 0)
	} else {
		fd, err = syscall.Openat(parent, path.Base(e.Path), flags, 0)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", e.Path, err)
	}
	f := os.NewFile(uintptr(fd), e.Path)
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	raw := st.Sys().(*syscall.Stat_t)
	mismatch := fmt.Errorf("hostinstall: unexpected metadata or content at %s", e.Path)
	if directory {
		if !st.IsDir() {
			return mismatch
		}
	} else if !st.Mode().IsRegular() || raw.Nlink != 1 {
		return mismatch
	}
	if metadata {
		mode, _ := strconv.ParseUint(e.Mode, 8, 9)
		want := os.FileMode(mode)
		if directory {
			want |= os.ModeDir
		}
		if st.Mode() != want || raw.Uid != uint32(e.UID) || raw.Gid != uint32(e.GID) {
			return mismatch
		}
		if e.SharedWith != 0 {
			err = checkSharedFDACL(fd, e.UID, e.SharedWith, directory)
		} else {
			err = checkPrivateACL(fd, directory)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", e.Path, err)
		}
	}
	if !directory {
		if st.Size() != int64(len(e.data)) {
			return mismatch
		}
		data, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
		if err != nil {
			return err
		}
		if !bytes.Equal(data, e.data) {
			return mismatch
		}
		return nil
	}
	list := children[e.Path]
	names, err := f.Readdirnames(len(list) + 1)
	if err != nil && err != io.EOF {
		return err
	}
	if len(names) != len(list) {
		return mismatch
	}
	for _, child := range list {
		if err = checkEntry(ctx, dest, fd, child, children, metadata); err != nil {
			return err
		}
	}
	return nil
}

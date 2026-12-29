//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package wxbridge

import (
	"errors"
	"os"
	"syscall"
)

const storeOpenFlags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK

func storeLink(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

func storePrivateFile(_ *os.File, info os.FileInfo) bool {
	sys, ok := info.Sys().(*syscall.Stat_t)
	return ok && sys.Nlink == 1 && sys.Uid == uint32(os.Geteuid()) && info.Mode().Perm() == 0600
}

func storeLock(f *os.File) error {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrStoreBusy
	}
	return err
}

func storeSyncDir(r *os.Root) error {
	d, err := r.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func storePrivateDir(f *os.File, fresh bool) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	sys, ok := info.Sys().(*syscall.Stat_t)
	if !ok || sys.Uid != uint32(os.Geteuid()) {
		return ErrStoreUnsafe
	}
	if fresh {
		return f.Chmod(0700)
	}
	if info.Mode().Perm() != 0700 {
		return ErrStoreUnsafe
	}
	return nil
}

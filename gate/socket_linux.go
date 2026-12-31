package gate

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"syscall"
)

// A gateway has its own primary group. The installer assigns the workspace
// group to the runtime directory and adds the gateway to that group.
var slotSocket = regexp.MustCompile("^gate(-[23])?[.]sock$")

func selectSocketGroup(workspace string, primary, dirGID int, lookup func(string) (*user.Group, error)) int {
	if dirGID >= 0 && dirGID != primary {
		return dirGID
	}
	if !workspaceAccount.MatchString(workspace + "c") {
		return -1
	}
	group, err := lookup(workspace)
	if err != nil {
		return -1
	}
	id, err := strconv.Atoi(group.Gid)
	if err != nil || id < 0 {
		return -1
	}
	return id
}

func socketGroup(name string) (int, error) {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return -1, errors.New("expected an absolute socket path")
	}
	dir := filepath.Dir(name)
	if !slotSocket.MatchString(filepath.Base(name)) {
		return -1, nil
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return -1, err
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() || int(owner.Uid) != os.Geteuid() || st.Mode().Perm()&0027 != 0 {
		return -1, errors.New("gate: expected a private gateway directory")
	}
	gid := selectSocketGroup(filepath.Base(dir), os.Getgid(), int(owner.Gid), user.LookupGroup)
	if gid >= 0 && gid != os.Getegid() {
		ids, err := os.Getgroups()
		if err != nil {
			return -1, err
		}
		if !slices.Contains(ids, gid) {
			return -1, errors.New("gate: gateway is not in the workspace group")
		}
	}
	return gid, nil
}

// An existing lock remains in place between runs. A slot always locks the
// same inode, even if an earlier listener is closing concurrently.
func gateFileLock(path string) (func(), error) {
	lock := path + ".lock"
	f, err := os.OpenFile(lock, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || owner.Nlink != 1 || int(owner.Uid) != os.Geteuid() {
		f.Close()
		return nil, errors.New("gate: expected a private lock file")
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	if now, e := os.Lstat(lock); e != nil || !os.SameFile(st, now) {
		f.Close()
		return nil, errors.New("gate: slot lock changed")
	}
	return func() { f.Close() }, nil
}

func publishSocket(l *controlListener, gid int) error {
	st, err := os.Lstat(l.path)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSocket == 0 || !os.SameFile(st, l.inode) {
		return errors.New("gate: socket changed before publication")
	}
	if gid >= 0 {
		if err = os.Lchown(l.path, -1, gid); err != nil {
			return err
		}
		dir := filepath.Dir(l.path)
		parent, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		// The normal deployment has already assigned the correct group.
		// Only the wsNN group lookup fallback can change an existing group.
		if int(parent.Sys().(*syscall.Stat_t).Gid) != gid {
			if !parent.IsDir() || !workspaceAccount.MatchString(filepath.Base(dir)+"c") ||
				int(parent.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() || parent.Mode().Perm() != 0750 {
				return errors.New("gate: unexpected runtime directory")
			}
			if err = os.Lchown(dir, -1, gid); err != nil {
				return err
			}
		}
	}
	if err = os.Chmod(l.path, 0660); err != nil {
		return err
	}
	final, err := os.Lstat(l.path)
	if err != nil {
		return err
	}
	if !os.SameFile(final, l.inode) || final.Mode().Perm() != 0660 ||
		(gid >= 0 && int(final.Sys().(*syscall.Stat_t).Gid) != gid) {
		return errors.New("gate: socket identity or group changed")
	}
	l.inode = final
	return nil
}

// Linux directory ownership and peer checks for the local control stream.
package pcagent

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"
	"time"
)

var localGate = regexp.MustCompile("^/run/(compute|workspace-compute/ws0[1-9])/gate(-[23])?[.]sock$")

// The deployment path is checked before connect(2).  Lstat on the socket and
// its immediate directory is not enough when an ancestor such as
// /run/workspace-compute has been replaced by a symlink.  Rejecting symlinked
// ancestors keeps the path identity stable for the subsequent peer-credential
// check.  The peer check still protects the small race after this walk.
func validateGatePath(name string) error {
	if filepath.Clean(name) != name {
		return ErrRefused
	}
	for dir := filepath.Dir(name); ; dir = filepath.Dir(dir) {
		st, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		// A group- or other-writable non-sticky ancestor lets an unrelated
		// account replace the runtime directory after this check and before
		// connect(2).  The deployment directory itself is checked separately
		// by GateUID.  Sticky directories such as /tmp retain their normal
		// per-entry ownership rule and are allowed here.
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() ||
			st.Mode().Perm()&0022 != 0 && st.Mode()&os.ModeSticky == 0 {
			return ErrRefused
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
	}
}

func GateUID(name string) (uint32, error) {
	if !localGate.MatchString(name) {
		return 0, ErrRefused
	}
	if err := validateGatePath(name); err != nil {
		return 0, err
	}
	// Discovery normally filters with isSocket, but the one-shot client gets
	// here directly.  Refuse symlinks and ordinary files before dialing.  The
	// peer credential check below still protects the small race between this
	// check and connect(2).
	socket, err := os.Lstat(name)
	if err != nil {
		return 0, err
	}
	st, err := os.Lstat(filepath.Dir(name))
	if err != nil {
		return 0, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() || st.Mode().Perm() != 0750 || sys.Uid == 0 || sys.Uid == uint32(os.Geteuid()) {
		return 0, ErrRefused
	}
	if err := validateGateSocket(socket, st); err != nil {
		return 0, ErrRefused
	}
	groups, err := os.Getgroups()
	if err != nil || !(int(sys.Gid) == os.Getegid() || slices.Contains(groups, int(sys.Gid))) {
		return 0, ErrRefused
	}
	return sys.Uid, nil
}
func isGate(c *net.UnixConn, uid uint32) error {
	raw, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var peer *syscall.Ucred
	var inner error
	if err = raw.Control(func(fd uintptr) {
		peer, inner = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return err
	}
	if inner != nil {
		return inner
	}
	if peer == nil || peer.Uid != uid {
		return ErrRefused
	}
	return nil
}
func connect(ctx context.Context, name string, uid uint32) (net.Conn, error) {
	if !localGate.MatchString(name) {
		return nil, ErrRefused
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "unix", name)
	if err != nil {
		return nil, err
	}
	local, ok := c.(*net.UnixConn)
	if !ok || isGate(local, uid) != nil {
		c.Close()
		return nil, ErrRefused
	}
	return local, nil
}

// validateGateSocket checks the socket identity before connect(2). The gate
// listener publishes a single 0660 socket owned by the gate account and the
// runtime directory group. Checking the inode owner, group and link count
// prevents a stale or substituted socket from becoming a deployment identity
// oracle even when the directory itself still looks correct.
func validateGateSocket(socket, dir os.FileInfo) error {
	if socket == nil || socket.Mode()&os.ModeSocket == 0 || socket.Mode().Perm() != 0660 {
		return ErrRefused
	}
	sys, ok := socket.Sys().(*syscall.Stat_t)
	if !ok || sys.Nlink != 1 {
		return ErrRefused
	}
	if dir == nil {
		return nil
	}
	ds, ok := dir.Sys().(*syscall.Stat_t)
	if !ok || !dir.IsDir() || sys.Uid != ds.Uid || sys.Gid != ds.Gid {
		return ErrRefused
	}
	return nil
}
func Run(ctx context.Context, name string, uid uint32) error {
	return run(ctx, name, uid, IdleTimeout, connect)
}
func RunPersistent(ctx context.Context, name string, uid uint32) error {
	return run(ctx, name, uid, 0, connect)
}

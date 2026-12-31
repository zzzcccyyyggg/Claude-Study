package hostinstall

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	aclAccess  = "system.posix_acl_access"
	aclDefault = "system.posix_acl_default"
)

// Linux posix_acl_xattr_header and posix_acl_xattr_entry are little endian.
// Name both users so the workspace can also access files created by wsNNf.
func sharedACL(ownerUID, fileUID int, directory bool) ([]byte, error) {
	const (
		version  = 2
		userObj  = 0x01
		user     = 0x02
		groupObj = 0x04
		mask     = 0x10
		other    = 0x20
		noID     = ^uint32(0)
	)
	if ownerUID < 1000 || fileUID < 1000 || ownerUID == fileUID ||
		uint64(ownerUID) >= uint64(noID) || uint64(fileUID) >= uint64(noID) {
		return nil, errors.New("hostinstall: invalid shared data UIDs")
	}
	// The kernel requires named user entries in ascending UID order.
	if ownerUID > fileUID {
		ownerUID, fileUID = fileUID, ownerUID
	}
	perm := uint16(6)
	if directory {
		perm = 7
	}
	raw := make([]byte, 0, 4+6*8)
	raw = binary.LittleEndian.AppendUint32(raw, version)
	entry := func(tag, bits uint16, id uint32) {
		raw = binary.LittleEndian.AppendUint16(raw, tag)
		raw = binary.LittleEndian.AppendUint16(raw, bits)
		raw = binary.LittleEndian.AppendUint32(raw, id)
	}
	entry(userObj, perm, noID)
	entry(user, perm, uint32(ownerUID))
	entry(user, perm, uint32(fileUID))
	entry(groupObj, 0, noID)
	entry(mask, perm, noID)
	entry(other, 0, noID)
	return raw, nil
}

// Pin each component so neither a parent symlink nor a changed final name
// can redirect the ACL write. Never wait for a writer on an unexpected FIFO.
func openACLTarget(path string, directory bool) (int, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return -1, errors.New("hostinstall: expected an absolute staging path")
	}
	const flags = syscall.O_RDONLY | syscall.O_CLOEXEC | syscall.O_NOFOLLOW
	fd, err := syscall.Open("/", flags|syscall.O_DIRECTORY, 0)
	if err != nil {
		return -1, err
	}
	parts := strings.Split(path[1:], "/")
	for i, name := range parts {
		mode := flags | syscall.O_DIRECTORY
		if !directory && i == len(parts)-1 {
			mode = flags | syscall.O_NONBLOCK | syscall.O_NOCTTY
		}
		next, err := syscall.Openat(fd, name, mode, 0)
		syscall.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

func checkACLTarget(fd, ownerUID int, directory, shared bool) error {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return err
	}
	mode := uint32(syscall.S_IFREG | 0600)
	if directory {
		mode = syscall.S_IFDIR | 0700
	}
	if shared {
		// The group mode bits of a POSIX ACL represent its effective mask.
		mode |= (mode & 0700) >> 3
	}
	if st.Uid != uint32(ownerUID) || uint32(st.Mode) != mode || (!directory && st.Nlink != 1) {
		return errors.New("hostinstall: unexpected data owner, type, mode or link count")
	}
	return nil
}

// syscall exposes Setxattr by pathname only. Use the descriptor variant
// directly to modify the inode checked by Fstat, without reopening a path.
func setFDACL(fd int, name string, raw []byte) error {
	attr, err := syscall.BytePtrFromString(name)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_FSETXATTR, uintptr(fd), uintptr(unsafe.Pointer(attr)),
		uintptr(unsafe.Pointer(unsafe.SliceData(raw))), uintptr(len(raw)), 0, 0)
	if errno != 0 {
		return os.NewSyscallError("fsetxattr "+name, errno)
	}
	return nil
}

func removeFDACL(fd int, name string) error {
	attr, err := syscall.BytePtrFromString(name)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall6(syscall.SYS_FREMOVEXATTR, uintptr(fd), uintptr(unsafe.Pointer(attr)), 0, 0, 0, 0)
	if errno != 0 && errno != syscall.ENODATA {
		return os.NewSyscallError("fremovexattr "+name, errno)
	}
	return nil
}

// Passing a nil buffer queries the size without reading the attribute.
func getFDACL(fd int, name string, raw []byte) (int, error) {
	attr, err := syscall.BytePtrFromString(name)
	if err != nil {
		return 0, err
	}
	n, _, errno := syscall.Syscall6(syscall.SYS_FGETXATTR, uintptr(fd), uintptr(unsafe.Pointer(attr)),
		uintptr(unsafe.Pointer(unsafe.SliceData(raw))), uintptr(len(raw)), 0, 0)
	if errno != 0 {
		return 0, os.NewSyscallError("fgetxattr "+name, errno)
	}
	return int(n), nil
}

// checkPrivateACL expects an already opened and type-checked inode.
// A restrictive mode may still hide named users behind a zero mask.
func checkPrivateACL(fd int, directory bool) error {
	for _, name := range []string{aclAccess, aclDefault} {
		if !directory && name == aclDefault {
			break
		}
		_, err := getFDACL(fd, name, nil)
		if err == nil {
			return errors.New("hostinstall: unexpected " + name)
		}
		if !errors.Is(err, syscall.ENODATA) {
			return err
		}
	}
	return nil
}

// setSharedACL is only for newly populated, private staging trees. The caller
// owns the staging parent and discards the whole tree on any installation error.
func setSharedACL(path string, ownerUID, fileUID int, directory bool) error {
	raw, err := sharedACL(ownerUID, fileUID, directory)
	if err != nil {
		return err
	}
	fd, err := openACLTarget(path, directory)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	if err := checkACLTarget(fd, ownerUID, directory, false); err != nil {
		return err
	}
	if directory {
		// Install inheritance before granting access to the directory.
		if err := setFDACL(fd, aclDefault, raw); err != nil {
			return err
		}
	}
	return setFDACL(fd, aclAccess, raw)
}

func checkSharedACL(path string, ownerUID, fileUID int, directory bool) error {
	fd, err := openACLTarget(path, directory)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	return checkSharedFDACL(fd, ownerUID, fileUID, directory)
}

// Verify permissions on the same descriptor used to check file content.
// Mode alone cannot detect a swapped user or a missing default ACL.
func checkSharedFDACL(fd, ownerUID, fileUID int, directory bool) error {
	want, err := sharedACL(ownerUID, fileUID, directory)
	if err != nil {
		return err
	}
	if err := checkACLTarget(fd, ownerUID, directory, true); err != nil {
		return err
	}
	check := func(name string) error {
		raw := make([]byte, len(want))
		n, err := getFDACL(fd, name, raw)
		if err != nil {
			return err
		}
		if n != len(want) || !bytes.Equal(raw, want) {
			return errors.New("hostinstall: unexpected " + name)
		}
		return nil
	}
	if err := check(aclAccess); err != nil {
		return err
	}
	if directory {
		return check(aclDefault)
	}
	return nil
}

// repairPermissions changes only the already-validated inode. Opening every
// component with O_NOFOLLOW prevents a later path replacement from redirecting
// ownership, mode or ACL changes outside the image.
func repairPermissions(name string, uid, gid int, mode os.FileMode, fileUID int, directory bool) error {
	fd, err := openACLTarget(name, directory)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	if err = syscall.Fchown(fd, uid, gid); err != nil {
		return err
	}
	if err = syscall.Fchmod(fd, uint32(mode.Perm())); err != nil {
		return err
	}
	if fileUID != 0 {
		raw, err := sharedACL(uid, fileUID, directory)
		if err != nil {
			return err
		}
		if directory {
			if err = setFDACL(fd, aclDefault, raw); err != nil {
				return err
			}
		}
		return setFDACL(fd, aclAccess, raw)
	}
	if err = removeFDACL(fd, aclAccess); err != nil {
		return err
	}
	if directory {
		return removeFDACL(fd, aclDefault)
	}
	return nil
}

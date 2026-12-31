//go:build !windows

package pcagent

import (
	"os"
	"syscall"
)

func validateIdentityFile(st os.FileInfo) error {
	if st == nil || !st.Mode().IsRegular() || st.Size() < 2 || st.Size() > identityMaxBytes {
		return ErrRefused
	}
	// A pairing manifest contains a bearer-token digest and must not be writable
	// by another account.  Group/other read permission is also rejected so a
	// copied token cannot be recovered from a shared cache directory.
	if st.Mode().Perm()&0077 != 0 {
		return ErrRefused
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || sys.Nlink != 1 {
		return ErrRefused
	}
	return nil
}

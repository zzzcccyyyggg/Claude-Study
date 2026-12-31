//go:build windows

package pcagent

import "os"

// Windows ACLs are not represented by FileMode.  The installer must place the
// file in the user's private cache and the normal ACL audit remains the source
// of truth.  We still reject links, directories and oversized files here.
func validateIdentityFile(st os.FileInfo) error {
	if st == nil || !st.Mode().IsRegular() || st.Size() < 2 || st.Size() > identityMaxBytes {
		return ErrRefused
	}
	return nil
}

package workspace

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// ReadBridgeHome reads the fixed .wxbridge/status.json in an explicitly
// supplied offline home tree. Never use a path supplied by a chat event.
// The caller must select the communication user's current allocation and
// pass only the projection from ParseBridgeStatus to the management UI.
// A present empty document is non-nil. Only ErrHomeMissing means absent.
func ReadBridgeHome(root, user string) ([]byte, error) {
	if !ValidHomeName(user) || root == "" || !utf8.ValidString(root) || strings.ContainsRune(root, 0) ||
		strings.HasPrefix(filepath.ToSlash(root), "//") || filepath.VolumeName(root) != "" && !filepath.IsAbs(root) {
		return nil, ErrInvalid
	}
	for part := range strings.SplitSeq(filepath.ToSlash(root), "/") {
		if part == ".." {
			return nil, ErrInvalid
		}
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, ErrHomeUnreadable
	}
	volume := filepath.VolumeName(abs)
	base := volume + string(filepath.Separator)
	if len(volume) > 2 || abs == base {
		return nil, ErrInvalid
	}
	dirs := strings.Split(strings.TrimPrefix(abs, base), string(filepath.Separator))
	f, err := openBridgeHome(base, dirs, user)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// Recheck the bound while reading in case the writer grew the file
	// after the metadata check. Do not return a prefix on failure.
	data, err := io.ReadAll(io.LimitReader(f, BridgeStatusLimit+1))
	if err != nil {
		return nil, ErrHomeUnreadable
	}
	if len(data) > BridgeStatusLimit {
		return nil, ErrHomeNotOurs
	}
	return data, nil
}

func bridgeHomeOpenError(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return ErrHomeMissing
	}
	return ErrHomeUnreadable
}

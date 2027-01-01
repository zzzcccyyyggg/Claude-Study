package fence

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const MiB = 1024 * 1024

var errPath = errors.New("path must remain inside the station root")

func Resolve(root, rel string) (string, error) {
	return resolve(root, rel, false)
}

func ResolveDir(root, rel string) (string, error) {
	abs, err := resolve(root, rel, true)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("path is not a directory")
	}
	return abs, nil
}

func resolve(root, rel string, allowRoot bool) (string, error) {
	if (strings.TrimSpace(rel) == "" && rel != "") || strings.ContainsAny(rel, ":\x00") ||
		strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) {
		return "", errPath
	}
	rel = strings.ReplaceAll(rel, `\`, "/")
	for _, part := range strings.Split(rel, "/") {
		if part == ".." || (runtime.GOOS == "windows" && part != "" && part != "." &&
			(!filepath.IsLocal(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " "))) {
			return "", errPath
		}
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	root, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if allowRoot && (rel == "" || rel == ".") {
		return root, nil
	}
	if clean == "." {
		return "", errPath
	}

	current := root
	parts := strings.Split(clean, string(filepath.Separator))
	for i, part := range parts {
		current = filepath.Join(current, part)
		// Lstat distinguishes a missing new component from a dangling link.
		if _, err := os.Lstat(current); errors.Is(err, fs.ErrNotExist) {
			return filepath.Join(append([]string{current}, parts[i+1:]...)...), nil
		} else if err != nil {
			return "", err
		}
		current, err = filepath.EvalSymlinks(current)
		if err != nil {
			return "", err
		}
		fromRoot, err := filepath.Rel(root, current)
		if err != nil || fromRoot == "." || fromRoot == ".." ||
			strings.HasPrefix(fromRoot, ".."+string(filepath.Separator)) {
			return "", errPath
		}
	}
	return current, nil
}

func DirUsageMB(root string) (int64, error) {
	size, _, err := UsageContext(context.Background(), root)
	return size / MiB, err
}

func UsageContext(ctx context.Context, root string) (size, files int64, err error) {
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		files++
		return nil
	})
	return size, files, err
}

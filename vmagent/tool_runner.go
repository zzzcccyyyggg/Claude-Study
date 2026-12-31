package vmagent

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"wscompute/vmproto"
)

// ToolchainRunner is deliberately opt-in. A nil runner leaves the replay
// process in receipt-only mode, while a guest-local runner can perform the
// original install operation. The root is the private station filesystem and
// must never be a host-wide directory.
type ToolchainRunner interface {
	InstallArchive(context.Context, *os.Root, vmproto.ToolchainPin) error
	InstallApt(context.Context, []string) error
}

// LinuxToolchainRunner performs the two side effects used by the original
// guest toolchain path. Construct it only inside the VM namespace. It uses
// fixed argv for apt-get and HTTPS catalog URLs, then verifies the archive
// digest before extraction. No shell is involved.
type LinuxToolchainRunner struct {
	HTTP    *http.Client
	AptPath string
	XZPath  string
}

func NewLinuxToolchainRunner() *LinuxToolchainRunner {
	return &LinuxToolchainRunner{
		HTTP:    &http.Client{Timeout: 20 * time.Minute},
		AptPath: "/usr/bin/apt-get",
		XZPath:  "/usr/bin/xz",
	}
}

const (
	toolArchiveLimit = int64(2 << 30)
	toolExtractLimit = int64(8 << 30)
)

func (r *LinuxToolchainRunner) InstallApt(ctx context.Context, packages []string) error {
	if runtime.GOOS != "linux" {
		return errors.New("real apt installation requires a Linux guest")
	}
	if len(packages) == 0 || r == nil || r.AptPath == "" {
		return errors.New("empty apt request")
	}
	args := []string{"-y", "--no-install-recommends", "install"}
	for _, name := range packages {
		if !vmproto.ValidAptPackage(name) {
			return fmt.Errorf("invalid apt package %q", name)
		}
		args = append(args, name)
	}
	cmd := exec.CommandContext(ctx, r.AptPath, args...)
	cmd.Env = []string{"DEBIAN_FRONTEND=noninteractive", "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	return cmd.Run()
}

func (r *LinuxToolchainRunner) InstallArchive(ctx context.Context, root *os.Root, pin vmproto.ToolchainPin) error {
	if r == nil {
		return errors.New("nil toolchain runner")
	}
	if err := validateToolRoot(root); err != nil {
		return err
	}
	if !strings.HasPrefix(pin.URL, "https://") || !validHash(pin.SHA256) {
		return errors.New("invalid toolchain pin")
	}
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil {
		return errors.New("toolchain catalog unavailable")
	}
	fixed := false
	for _, candidate := range pins {
		if candidate == pin {
			fixed = true
			break
		}
	}
	if !fixed {
		return errors.New("toolchain pin is not in the embedded catalog")
	}
	if pin.Root == "" || strings.ContainsRune(pin.Root, 0) || !supportedToolArchiveFormat(pin.Format) {
		return fmt.Errorf("unsupported archive format %q", pin.Format)
	}
	if runtime.GOOS != "linux" {
		return errors.New("real tool installation requires a Linux guest")
	}
	client := r.HTTP
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Minute}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pin.URL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("tool download returned %s", resp.Status)
	}
	tmp := resultTemp()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	h := sha256.New()
	count, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, toolArchiveLimit+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if count > toolArchiveLimit {
		return errors.New("tool archive is too large")
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, pin.SHA256) {
		return fmt.Errorf("tool archive checksum mismatch: got %s", got)
	}
	target := path.Join("tools", pin.ID)
	stage := path.Join("tools", resultTemp())
	backup := path.Join("tools", resultTemp())
	if err := makeToolDir(root, stage); err != nil {
		return err
	}
	defer root.RemoveAll(stage)
	var extractErr error
	if pin.Format == "tar.gz" {
		extractErr = extractTarGz(root, tmp, pin, stage)
	} else if pin.Format == "tar.xz" {
		extractErr = r.extractTarXZ(ctx, root, tmp, pin, stage)
	} else {
		extractErr = extractZip(root, tmp, pin, stage)
	}
	if extractErr != nil {
		return extractErr
	}
	return replaceToolDirectory(root, stage, target, backup)
}

func supportedToolArchiveFormat(format string) bool {
	return format == "tar.gz" || format == "tar.xz" || format == "zip"
}

// replaceToolDirectory swaps a fully extracted staging directory into place.
// The previous installation is retained until the new tree is visible and is
// restored if cleanup of the backup fails. This keeps a failed update from
// destroying a known-good receipt's files.
func replaceToolDirectory(root *os.Root, stage, target, backup string) error {
	if root == nil || stage == "" || target == "" || backup == "" {
		return errors.New("invalid tool directory replacement")
	}
	if info, err := root.Lstat(stage); err != nil || !info.IsDir() {
		return errors.New("tool staging directory is missing")
	}
	hadOld := false
	if info, err := root.Lstat(target); err == nil {
		if !info.IsDir() {
			return errors.New("existing tool path is not a directory")
		}
		if err = root.Rename(target, backup); err != nil {
			return err
		}
		hadOld = true
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := root.Rename(stage, target); err != nil {
		if hadOld {
			_ = root.Rename(backup, target)
		}
		return err
	}
	if !hadOld {
		return nil
	}
	if err := root.RemoveAll(backup); err != nil {
		_ = root.RemoveAll(target)
		_ = root.Rename(backup, target)
		return fmt.Errorf("remove previous tool installation: %w", err)
	}
	return nil
}

// validateToolRoot prevents an explicitly injected runner from being pointed
// at a host-wide or world-writable directory. The normal station path is a
// private .pc/offline-tools root. A VM adapter must pass an already-open root
// for the guest's private filesystem.
func validateToolRoot(root *os.Root) error {
	if root == nil {
		return errors.New("toolchain root is required")
	}
	name := root.Name()
	clean := filepath.Clean(name)
	if !filepath.IsAbs(name) || clean == filepath.Dir(clean) {
		return errors.New("toolchain root must be an absolute private directory")
	}
	info, err := root.Lstat(".")
	if err != nil || !info.IsDir() {
		return errors.New("toolchain root is not a directory")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0002 != 0 {
		return errors.New("toolchain root is world-writable")
	}
	return nil
}

func makeToolDir(root *os.Root, rel string) error {
	parent, leaf, err := copyParent(root, rel, true)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err = parent.Mkdir(leaf, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	return nil
}

func archiveMember(name, wantRoot string) (string, bool) {
	name = strings.ReplaceAll(name, "\\", "/")
	raw := strings.TrimSuffix(name, "/")
	clean := path.Clean(raw)
	if raw == "" || strings.ContainsRune(raw, 0) || clean == "." || strings.HasPrefix(raw, "/") || clean != raw || strings.HasPrefix(clean, "../") || clean == ".." {
		return "", false
	}
	prefix := wantRoot + "/"
	if clean == wantRoot {
		return "", true
	}
	if !strings.HasPrefix(clean, prefix) {
		return "", false
	}
	return strings.TrimPrefix(clean, prefix), true
}

func writeToolMember(root *os.Root, base, name string, mode os.FileMode, src io.Reader, limit *int64) error {
	if name == "" {
		return nil
	}
	parent, leaf, err := copyParent(root, path.Join(base, name), true)
	if err != nil {
		return err
	}
	defer parent.Close()
	f, err := parent.OpenFile(leaf, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode.Perm()&0777)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(io.MultiWriter(f, toolLimitWriter{limit}), src)
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	*limit += n
	if *limit > toolExtractLimit {
		return errors.New("expanded tool archive is too large")
	}
	return nil
}

type toolLimitWriter struct{ n *int64 }

func (w toolLimitWriter) Write(p []byte) (int, error) {
	if *w.n+int64(len(p)) > toolExtractLimit {
		return 0, errors.New("expanded tool archive is too large")
	}
	return len(p), nil
}

func ensureToolMemberDir(root *os.Root, base, name string) error {
	if name == "" {
		return nil
	}
	parent, leaf, err := copyParent(root, path.Join(base, name), true)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err = parent.Mkdir(leaf, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	return nil
}

func extractTarGz(root *os.Root, archive string, pin vmproto.ToolchainPin, base string) error {
	f, err := root.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	return extractTarReader(root, tar.NewReader(gz), pin, base)
}

// extractTarXZ streams a guest-local xz process into the same tar reader used
// by gzip archives. The executable and argument vector are fixed, and no
// shell is involved. Keeping the compressed stream on stdout avoids writing a
// second untrusted temporary archive to the guest filesystem.
func (r *LinuxToolchainRunner) extractTarXZ(ctx context.Context, root *os.Root, archive string, pin vmproto.ToolchainPin, base string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	xzPath := r.XZPath
	if xzPath == "" {
		xzPath = "/usr/bin/xz"
	}
	if !filepath.IsAbs(xzPath) {
		return errors.New("xz executable path must be absolute")
	}
	archivePath := filepath.Join(root.Name(), filepath.FromSlash(archive))
	cmd := exec.CommandContext(ctx, xzPath, "-dc", "--", archivePath)
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	extractErr := extractTarReader(root, tar.NewReader(stdout), pin, base)
	if extractErr != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if extractErr != nil {
		return extractErr
	}
	if waitErr != nil {
		return fmt.Errorf("xz: %w", waitErr)
	}
	return nil
}

func extractTarReader(root *os.Root, tarReader *tar.Reader, pin vmproto.ToolchainPin, base string) error {
	var total int64
	for {
		h, e := tarReader.Next()
		if errors.Is(e, io.EOF) {
			return nil
		}
		if e != nil {
			return e
		}
		rel, ok := archiveMember(h.Name, pin.Root)
		if !ok {
			return fmt.Errorf("archive member outside pinned root: %q", h.Name)
		}
		if rel == "" {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if e = ensureToolMemberDir(root, base, rel); e != nil {
				return e
			}
		case tar.TypeReg:
			if !toolMemberFits(total, h.Size) {
				return errors.New("expanded tool archive is too large")
			}
			if e = writeToolMember(root, base, rel, h.FileInfo().Mode(), tarReader, &total); e != nil {
				return e
			}
		default:
			return fmt.Errorf("unsupported tar member type %d", h.Typeflag)
		}
	}
}

func toolMemberFits(total, size int64) bool {
	return size >= 0 && size <= toolExtractLimit && total >= 0 && total <= toolExtractLimit-size
}

func extractZip(root *os.Root, archive string, pin vmproto.ToolchainPin, base string) error {
	f, err := root.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	z, err := zip.NewReader(f, info.Size())
	if err != nil {
		return err
	}
	var total int64
	for _, item := range z.File {
		rel, ok := archiveMember(item.Name, pin.Root)
		if !ok {
			return fmt.Errorf("archive member outside pinned root: %q", item.Name)
		}
		if rel == "" {
			continue
		}
		if item.Mode()&os.ModeSymlink != 0 || item.Mode()&os.ModeType != 0 && !item.Mode().IsDir() {
			return fmt.Errorf("unsupported zip member type %q", item.Name)
		}
		if item.FileInfo().IsDir() || strings.HasSuffix(item.Name, "/") {
			if err = ensureToolMemberDir(root, base, rel); err != nil {
				return err
			}
			continue
		}
		stream, e := item.Open()
		if e != nil {
			return e
		}
		e = writeToolMember(root, base, rel, item.Mode(), stream, &total)
		stream.Close()
		if e != nil {
			return e
		}
	}
	return nil
}

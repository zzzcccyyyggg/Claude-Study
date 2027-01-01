package vmagent

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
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
		HTTP:    toolHTTPClient(nil),
		AptPath: "/usr/bin/apt-get",
		XZPath:  "/usr/bin/xz",
	}
}

const (
	toolArchiveLimit = int64(512 << 20)
	toolExtractLimit = int64(2 << 30)
	toolStreamLimit  = int64(0x90000000)
	toolEntryLimit   = 150000
)

func (r *LinuxToolchainRunner) InstallArchive(ctx context.Context, root *os.Root, pin vmproto.ToolchainPin) error {
	return r.installWithReceipt(ctx, root, pin, nil)
}

// Keep the lock through the optional receipt update. An independent remover
// must never see a committed archive tree and a stale inventory in between.
func (r *LinuxToolchainRunner) installWithReceipt(ctx context.Context, root *os.Root, pin vmproto.ToolchainPin, commit func(bool) error) error {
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
	if ctx == nil {
		return os.ErrInvalid
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	target := path.Join("tools", toolDirName(pin.ID))
	tools, _, err := copyParent(root, target, true)
	if err != nil {
		return err
	}
	defer tools.Close()
	info, err := tools.Stat(".")
	if err != nil || !toolOwner(info) || info.Mode().Perm()&0022 != 0 {
		return os.ErrPermission
	}
	checkParent := func() error {
		latest, err := root.Lstat("tools")
		if err != nil || !latest.IsDir() || !os.SameFile(info, latest) || !toolOwner(latest) || latest.Mode().Perm()&0022 != 0 {
			return os.ErrPermission
		}
		if _, err := tools.Lstat(archiveRemovalDir); !os.IsNotExist(err) {
			return errors.New("工具目录存在未处理的事务")
		}
		return ctx.Err()
	}
	release, err := lockArchiveTools(ctx, tools)
	if err != nil {
		return err
	}
	defer release()
	if err := checkParent(); err != nil {
		return err
	}
	finish := func(existing bool) error {
		if err := checkParent(); err != nil {
			return err
		}
		if commit == nil {
			return nil
		}
		receipt, err := readArchiveReceipt(tools, toolDirName(pin.ID), pin.ID)
		if err != nil || receipt.Version != pin.Version || receipt.SHA256 != pin.SHA256 {
			return errors.New("工具目录与安装记录不匹配")
		}
		return commit(existing)
	}
	if _, e := root.Lstat(target); e == nil {
		receipt, readErr := readArchiveReceipt(root, target, pin.ID)
		if readErr != nil {
			return readErr
		}
		if receipt.Version == pin.Version && receipt.SHA256 == pin.SHA256 {
			return finish(true)
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	client := toolHTTPClient(r.HTTP)
	if r.HTTP == nil || r.HTTP.Transport == nil {
		defer client.CloseIdleConnections()
	}
	tmp, err := downloadToolArchive(ctx, root, client, pin)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	if err := checkParent(); err != nil {
		return err
	}
	if err := r.installToolArchive(ctx, root, tmp, pin, target); err != nil {
		return err
	}
	return finish(false)
}

func (r *LinuxToolchainRunner) installToolArchive(ctx context.Context, root *os.Root, tmp string, pin vmproto.ToolchainPin, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stage := path.Join("tools", resultTemp())
	backup := path.Join("tools", resultTemp())
	parent, leaf, err := copyParent(root, stage, true)
	if err != nil {
		return err
	}
	err = parent.Mkdir(leaf, 0700)
	parent.Close()
	if err != nil {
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
	if err := sealToolInstallation(root, stage, pin); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, e := root.Lstat(target); e == nil {
		if _, err := readArchiveReceipt(root, target, pin.ID); err != nil {
			return err
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	return replaceToolDirectory(root, stage, target, backup)
}

func validToolChild(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 &&
		!strings.ContainsAny(name, "/\\:\x00")
}

func supportedToolArchiveFormat(format string) bool {
	return format == "tar.gz" || format == "tar.xz" || format == "zip"
}

// replaceToolDirectory publishes a fully checked tree. Linux guests swap the
// old and new names with one renameat2. Never restore a partially removed tree
// if deleting a retired installation fails after commit.
func replaceToolDirectory(root *os.Root, stage, target, backup string) error {
	if err := validateToolRoot(root); err != nil {
		return err
	}
	if stage == target || target == backup || stage == backup {
		return os.ErrInvalid
	}
	for _, name := range []string{stage, target, backup} {
		if path.Dir(name) != "tools" || name != path.Clean(name) || !validToolChild(path.Base(name)) {
			return os.ErrInvalid
		}
	}
	parent, _, err := copyParent(root, stage, false)
	if err != nil {
		return err
	}
	defer parent.Close()
	if info, err := parent.Stat("."); err != nil || !toolOwner(info) ||
		runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0 {
		return os.ErrPermission
	}
	root, stage, target, backup = parent, path.Base(stage), path.Base(target), path.Base(backup)
	if _, err := root.Lstat(backup); err == nil {
		return os.ErrExist
	} else if !os.IsNotExist(err) {
		return err
	}
	if info, err := root.Lstat(stage); err != nil || !info.IsDir() || !toolOwner(info) {
		return errors.New("tool staging directory is missing")
	}
	hadOld := false
	if info, err := root.Lstat(target); err == nil {
		if !info.IsDir() || !toolOwner(info) || runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0 {
			return errors.New("existing tool path is not a trusted directory")
		}
		hadOld = true
	} else if !os.IsNotExist(err) {
		return err
	}
	if handled, err := atomicToolPublish(root, stage, target, hadOld); handled {
		return err
	}
	if hadOld {
		if err = root.Rename(target, backup); err != nil {
			return err
		}
	}
	if err := root.Rename(stage, target); err != nil {
		if hadOld {
			return errors.Join(err, root.Rename(backup, target))
		}
		return err
	}
	if !hadOld {
		return nil
	}
	if err := root.RemoveAll(backup); err != nil {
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
	if !toolOwner(info) || runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0 {
		return errors.New("toolchain root must be private to its owner")
	}
	return nil
}

func archiveMember(name, wantRoot string) (string, bool) {
	raw := strings.TrimPrefix(strings.TrimSuffix(name, "/"), "./")
	clean := path.Clean(raw)
	if raw == "" || len(raw) > 4096 || strings.ContainsAny(raw, "\\\x00") || clean == "." || strings.HasPrefix(raw, "/") || clean != raw || strings.HasPrefix(clean, "../") || clean == ".." {
		return "", false
	}
	prefix := wantRoot + "/"
	if clean == wantRoot {
		return "", true
	}
	if !strings.HasPrefix(clean, prefix) {
		return "", false
	}
	rel := strings.TrimPrefix(clean, prefix)
	first, _, _ := strings.Cut(rel, "/")
	if first == toolReceiptFile {
		return "", false
	}
	return rel, true
}

func writeToolMember(root *os.Root, base, name string, mode os.FileMode, src io.Reader, limit *int64) error {
	if name == "" {
		return os.ErrInvalid
	}
	parent, leaf, err := copyParent(root, path.Join(base, name), true)
	if err != nil {
		return err
	}
	defer parent.Close()
	f, err := parent.OpenFile(leaf, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	// Check each chunk before writing it. The total includes every earlier
	// member and every prior write, even when the input uses a short reader.
	out := toolLimitWriter{file: f, used: limit}
	if _, err = io.Copy(out, src); err == nil {
		perm := os.FileMode(0644)
		if mode.Perm()&0111 != 0 {
			perm = 0755
		}
		err = f.Chmod(perm)
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		_ = parent.Remove(leaf)
	}
	return err
}

type toolLimitWriter struct {
	file io.Writer
	used *int64
}

func (w toolLimitWriter) Write(p []byte) (int, error) {
	if !toolMemberFits(*w.used, int64(len(p))) {
		return 0, errors.New("expanded tool archive is too large")
	}
	n, err := w.file.Write(p)
	*w.used += int64(n)
	return n, err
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
	if err = parent.Mkdir(leaf, 0755); err != nil && !os.IsExist(err) {
		return err
	}
	if st, e := parent.Lstat(leaf); e != nil || !st.IsDir() {
		return os.ErrInvalid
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
	return readToolTar(root, gz, pin, base)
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
	compressed, err := root.Open(archive)
	if err != nil {
		return err
	}
	defer compressed.Close()
	cmd := exec.CommandContext(ctx, xzPath, "--decompress", "--stdout", "--memlimit-decompress=128MiB")
	cmd.Stdin = compressed
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	extractErr := readToolTar(root, stdout, pin, base)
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

// Count raw decompressed data separately from member payload. Drain the
// trailing blocks to verify the gzip checksum and to let xz exit cleanly.
func readToolTar(root *os.Root, src io.Reader, pin vmproto.ToolchainPin, base string) error {
	bounded := &io.LimitedReader{R: src, N: toolStreamLimit}
	if err := extractTarReader(root, tar.NewReader(bounded), pin, base); err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, bounded); err != nil {
		return err
	}
	if bounded.N == 0 {
		return errors.New("工具包的解压流超出上限")
	}
	return nil
}

func extractTarReader(root *os.Root, tarReader *tar.Reader, pin vmproto.ToolchainPin, base string) error {
	var total int64
	var links toolArchiveLinks
	for count := 0; ; count++ {
		h, e := tarReader.Next()
		if errors.Is(e, io.EOF) {
			return links.finish(root, base)
		}
		if e != nil {
			return e
		}
		if count >= toolEntryLimit || !toolMemberFits(total, h.Size) {
			return errors.New("工具包解压内容超出上限")
		}
		rel, ok := archiveMember(h.Name, pin.Root)
		if !ok {
			return fmt.Errorf("archive member outside pinned root: %q", h.Name)
		}
		if e = links.add(h, rel, pin.Root); e != nil {
			return e
		}
		if rel == "" {
			continue
		}
		switch h.Typeflag {
		case tar.TypeLink, tar.TypeSymlink:
			continue
		case tar.TypeDir:
			if e = ensureToolMemberDir(root, base, rel); e != nil {
				return e
			}
		case tar.TypeReg:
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
	if len(z.File) > toolEntryLimit {
		return errors.New("工具包解压内容超出上限")
	}
	var total int64
	var names toolArchiveLinks
	for _, item := range z.File {
		if item.UncompressedSize64 > uint64(toolExtractLimit) || !toolMemberFits(total, int64(item.UncompressedSize64)) {
			return errors.New("工具包中的文件过大")
		}
		rel, ok := archiveMember(item.Name, pin.Root)
		if !ok {
			return fmt.Errorf("archive member outside pinned root: %q", item.Name)
		}
		if item.Mode()&os.ModeSymlink != 0 || item.Mode()&os.ModeType != 0 && !item.Mode().IsDir() {
			return fmt.Errorf("unsupported zip member type %q", item.Name)
		}
		kind := byte(tar.TypeReg)
		if item.FileInfo().IsDir() || strings.HasSuffix(item.Name, "/") {
			kind = tar.TypeDir
		}
		if e := names.add(&tar.Header{Name: item.Name, Typeflag: kind, Size: int64(item.UncompressedSize64)}, rel, pin.Root); e != nil {
			return e
		}
		if rel == "" {
			continue
		}
		if kind == tar.TypeDir {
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
		e = errors.Join(e, stream.Close())
		if e != nil {
			return e
		}
	}
	return nil
}

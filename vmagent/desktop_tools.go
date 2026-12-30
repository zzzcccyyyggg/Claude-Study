package vmagent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"wscompute/station"
)

type verifiedFile struct {
	file string
	info os.FileInfo
	pin  station.ToolPin
}
type desktopTools struct {
	files     map[string]verifiedFile
	tableOnly bool
}

var desktopDependencies = []string{"ffmpeg.exe", "MediaInfo.exe", "duckdb.exe", "mutool.exe", "pandoc.exe", "pandoc.wasm"}
var errToolChanged = fileFailure("tool", "工具文件或校验值已变化")
var errToolRun = fileFailure("tool", "工具处理失败，请核对文件格式和输入内容")

func (f *FolderService) UseWindowsTools(dir string) error {
	return f.verifyDesktopTools(dir, desktopDependencies, false)
}

// UseWindowsTableTool opts into the pinned table engine alone. A database
// directory need not contain any of the optional document or media tools.
func (f *FolderService) UseWindowsTableTool(dir string) error {
	if len(filepath.VolumeName(dir)) != 2 {
		return errors.New("table tools require an absolute local drive path")
	}
	return f.verifyDesktopTools(dir, []string{"duckdb.exe"}, true)
}

func (f *FolderService) verifyDesktopTools(dir string, files []string, tableOnly bool) error {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" || !filepath.IsAbs(dir) {
		return errors.New("Windows x64 tools require an absolute local tool directory")
	}
	t := &desktopTools{files: map[string]verifiedFile{}, tableOnly: tableOnly}
	for _, name := range files {
		var pin station.ToolPin
		for _, q := range []string{"视频预览", "视频信息", "工具自检", "文档转PDF", "文档转Word"} {
			for _, p := range station.ToolPlan(q, false) {
				if p.File == name {
					pin = p
				}
			}
		}
		file := filepath.Join(dir, name)
		info, e := os.Lstat(file)
		if e != nil || !info.Mode().IsRegular() || info.Size() != pin.Size {
			return fmt.Errorf("missing or invalid sized tool %s", name)
		}
		fd, e := os.Open(file)
		if e != nil {
			return e
		}
		valid := pin.Verify(fd, false)
		if checkedClose(fd, info) != nil || !valid {
			return fmt.Errorf("digest mismatch for %s", name)
		}
		t.files[name] = verifiedFile{file, info, pin}
	}
	f.tools = t
	return nil
}
func (t *desktopTools) checked(name string) (verifiedFile, error) {
	v, ok := t.files[name]
	if !ok {
		return v, errToolChanged
	}
	st, e := os.Lstat(v.file)
	if e != nil || !st.Mode().IsRegular() || !unchanged(v.info, st) {
		return v, errToolChanged
	}
	return v, nil
}

// Every process uses a fresh private working directory. The CLI name and
// option set are selected by compiled task code. Source paths never appear
// in a tool invocation.
type taskDir struct {
	root  *os.Root
	name  string
	tools *desktopTools
	files *FolderService
}

func (f *FolderService) workspace() (*taskDir, error) {
	tmp := "work-" + resultTemp()
	if e := f.parts.Mkdir(tmp, 0700); e != nil {
		return nil, e
	}
	r, e := f.parts.OpenRoot(tmp)
	if e != nil {
		f.parts.Remove(tmp)
		return nil, e
	}
	return &taskDir{r, tmp, f.tools, f}, nil
}
func (w *taskDir) close() { w.root.Close(); w.files.parts.RemoveAll(w.name) }
func (w *taskDir) copyIn(ctx context.Context, logical, name string, max int64) (int64, error) {
	src, st, e := w.files.input(logical, max)
	if e != nil {
		return 0, e
	}
	dst, e := w.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		src.Close()
		return 0, e
	}
	n, e := io.CopyN(&taskWriter{ctx: ctx, w: dst, max: max}, src, st.Size())
	if ce := dst.Close(); e == nil {
		e = ce
	}
	if ce := checkedClose(src, st); e == nil {
		e = ce
	}
	return n, e
}
func (w *taskDir) publish(ctx context.Context, name, logical string, limit int64) (result station.TaskResult, err error) {
	fd, st, e := openCopySource(w.root, name)
	if e != nil {
		return result, e
	}
	defer fd.Close()
	if st.Size() == 0 || st.Size() > limit {
		return result, errTooLarge
	}
	return w.files.stageResult(ctx, logical, limit, func(dst io.Writer) error { _, e := io.CopyN(dst, fd, st.Size()); return e })
}

type limitedText struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *limitedText) Write(p []byte) (int, error) {
	n := len(p)
	left := b.limit - b.buf.Len()
	if n > left {
		p = p[:left]
		b.exceeded = true
	}
	_, _ = b.buf.Write(p)
	return n, nil
}
func (w *taskDir) execute(ctx context.Context, name string, args []string, stdin io.Reader, timeout time.Duration) (stdout, stderr []byte, err error) {
	switch name {
	case "ffmpeg.exe", "MediaInfo.exe", "duckdb.exe", "mutool.exe", "pandoc.exe":
	default:
		return nil, nil, errToolChanged
	}
	v, e := w.tools.checked(name)
	if e != nil {
		return nil, nil, e
	}
	dir := w.root.Name()
	run, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	c := exec.CommandContext(run, v.file, args...)
	c.WaitDelay = 2 * time.Second
	c.Dir = dir
	c.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"), "PATH=" + filepath.Dir(v.file),
		"TEMP=" + dir, "TMP=" + dir, "HOME=" + dir, "USERPROFILE=" + dir, "APPDATA=" + dir, "LOCALAPPDATA=" + dir, "LANG=C.UTF-8", "NO_COLOR=1", "AV_LOG_FORCE_NOCOLOR=1"}
	out := &limitedText{limit: 2 << 20}
	diagnostic := &limitedText{limit: 128 << 10}
	c.Stdin = stdin
	c.Stdout = out
	c.Stderr = diagnostic
	e = c.Run()
	if run.Err() != nil {
		return nil, nil, run.Err()
	}
	if e != nil {
		if os.Getenv("WSCOMPUTE_QA_TRACE") == "1" {
			fmt.Fprintln(os.Stderr, name, e, strings.TrimSpace(diagnostic.buf.String()))
		}
		return out.buf.Bytes(), diagnostic.buf.Bytes(), errToolRun
	}
	if out.exceeded {
		return nil, nil, errTooLarge
	}
	return out.buf.Bytes(), diagnostic.buf.Bytes(), nil
}

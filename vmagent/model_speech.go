package vmagent

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"wscompute/station"
)

const (
	speechCLI        = "whisper-cli.exe"
	speechModel      = "ggml-small-q5_1.bin"
	speechBundle     = "whisper-ggml-org-v1.8.2-win64.zip"
	speechBundleSize = 3832432
	speechBundleSHA  = "b1514ebc099765e39fa37eb780b92a140a94c86bb0b3b3d98226b38825979732"
)

// The upstream CLI is a separate, explicitly pinned fallback. Its DLLs
// travel only with that CLI. Never mix them with the station's standalone
// executables, or search the system PATH for an interpreter.
func (w *taskDir) unpackSpeechCLI(ctx context.Context, raw []byte) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	pin := station.ToolPin{Size: speechBundleSize, SHA256: speechBundleSHA}
	if !pin.Verify(bytes.NewReader(raw), false) {
		return errToolChanged
	}
	archive, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil {
		return errToolChanged
	}
	wanted := map[string]int64{
		speechCLI:       481280,
		"ggml-base.dll": 528384,
		"ggml-cpu.dll":  603648,
		"ggml.dll":      67584,
		"whisper.dll":   483840,
	}
	for _, f := range archive.File {
		name := filepath.Base(f.Name)
		size, ok := wanted[name]
		if !ok || f.Name != "Release/"+name {
			continue
		}
		if !f.Mode().IsRegular() || f.UncompressedSize64 != uint64(size) {
			return errToolChanged
		}
		src, e := f.Open()
		if e != nil {
			return errToolChanged
		}
		dst, e := w.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if e != nil {
			src.Close()
			return e
		}
		// Read through EOF to trigger archive/zip's CRC check.
		n, copyErr := io.Copy(&taskWriter{ctx: ctx, w: dst, max: size}, src)
		closeErr := src.Close()
		writeErr := dst.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if writeErr != nil {
			return writeErr
		}
		if copyErr != nil || closeErr != nil || n != size {
			return errToolChanged
		}
		delete(wanted, name)
	}
	if len(wanted) != 0 {
		return errToolChanged
	}
	return ctx.Err()
}

func (w *taskDir) speechFallback(ctx context.Context, base *os.Root) error {
	name := filepath.Join("packages", speechBundle)
	if _, e := base.Lstat(name); os.IsNotExist(e) {
		return fileFailure("unsupported", "本地缺少 "+speechCLI+" 或已校验的 "+speechBundle)
	}
	fd, st, e := openCopySource(base, name)
	if e != nil {
		return errToolChanged
	}
	if st.Size() != speechBundleSize {
		fd.Close()
		return errToolChanged
	}
	raw, e := io.ReadAll(io.LimitReader(fd, speechBundleSize+1))
	if ce := checkedClose(fd, st); ce != nil || e != nil {
		return errToolChanged
	}
	return w.unpackSpeechCLI(ctx, raw)
}

// Stream the exact model or standalone executable through the original
// digest check into a private snapshot. In particular the 181 MiB model is
// neither trusted by name nor loaded into a second in-memory buffer.
func (w *taskDir) copySpeechPin(ctx context.Context, root *os.Root, name string) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if name != speechCLI && name != speechModel {
		return errToolChanged
	}
	fd, st, e := openCopySource(root, name)
	if e != nil {
		return errToolChanged
	}
	var pin station.ToolPin
	for _, avx := range []bool{false, true} {
		for _, p := range station.ToolPlan("语音转文字", avx) {
			if p.File == name && p.Size == st.Size() {
				pin = p
			}
		}
	}
	if pin.File == "" {
		fd.Close()
		return errToolChanged
	}
	dst, e := w.root.OpenFile(name, os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0700)
	if e != nil {
		fd.Close()
		return e
	}
	copied := &taskWriter{ctx: ctx, w: dst, max: pin.Size}
	ok := pin.Verify(io.TeeReader(fd, copied), false)
	closeErr := dst.Close()
	checkErr := checkedClose(fd, st)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if closeErr != nil {
		return closeErr
	}
	if !ok || copied.n != pin.Size || checkErr != nil {
		return errToolChanged
	}
	return nil
}

func (w *taskDir) speechTools(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if w.tools == nil {
		return errToolChanged
	}
	anchor, e := w.tools.checked("ffmpeg.exe")
	if e != nil {
		return e
	}
	installed := filepath.Dir(anchor.file)
	base, e := os.OpenRoot(filepath.Dir(installed))
	if e != nil {
		return errToolChanged
	}
	defer base.Close()
	members, e := base.OpenRoot(filepath.Base(installed))
	if e != nil {
		return errToolChanged
	}
	defer members.Close()

	// Only genuine absence permits the alternative distribution. Broken
	// links, unreadable files and mismatches must be reported as failures.
	if _, e = members.Lstat(speechCLI); os.IsNotExist(e) {
		e = w.speechFallback(ctx, base)
	} else if e == nil {
		e = w.copySpeechPin(ctx, members, speechCLI)
	} else {
		return errToolChanged
	}
	if e != nil {
		return e
	}
	if _, e = members.Lstat(speechModel); os.IsNotExist(e) {
		return fileFailure("unsupported", "本地缺少已校验模型 "+speechModel)
	}
	return w.copySpeechPin(ctx, members, speechModel)
}

var errNoSpeech = fileFailure("notext", "没有识别到语音文字")

// The station ignores a track when every signed sample lies in [-32,32].
func (w *taskDir) requireSpeech(ctx context.Context) error {
	fd, st, e := openCopySource(w.root, "audio.pcm")
	if e != nil {
		return errModelSpeech
	}
	defer fd.Close()
	if _, e = speechHeader(st.Size()); e != nil {
		return e
	}
	var buf [32 << 10]byte
	for left := st.Size(); left > 0; {
		if e = ctx.Err(); e != nil {
			return e
		}
		b := buf[:min(int64(len(buf)), left)]
		if _, e = io.ReadFull(fd, b); e != nil {
			return errModelSpeech
		}
		left -= int64(len(b))
		for len(b) > 0 {
			x := int16(binary.LittleEndian.Uint16(b))
			if x < -32 || x > 32 {
				return nil
			}
			b = b[2:]
		}
	}
	return errNoSpeech
}

func speechArgs(args []string) ([]string, error) {
	if len(args) < 1 || len(args) > 2 {
		return nil, errFolderRequest
	}
	lang := "zh"
	if len(args) == 2 {
		lang = args[1]
	}
	switch lang {
	case "zh", "en", "auto":
	default:
		return nil, errFolderRequest
	}
	// The original worker chooses between one and two CPU threads. The
	// offline worker has no live scheduler and uses the Go process limit.
	threads := strconv.Itoa(min(2, runtime.GOMAXPROCS(0)))
	return []string{"-m", speechModel, "-ng", "-l", lang, "-t", threads, "-otxt", "-of", "transcript", "-f", "audio.wav"}, nil
}

func (w *taskDir) runSpeech(ctx context.Context, args []string) error {
	params, e := speechArgs(args)
	if e != nil {
		return e
	}
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return errToolChanged
	}
	if e = w.speechTools(ctx); e != nil {
		return e
	}
	dir, e := filepath.Abs(w.root.Name())
	if e != nil {
		return e
	}
	run, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(run, filepath.Join(dir, speechCLI), params...)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = []string{
		"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "WINDIR=" + os.Getenv("WINDIR"),
		"PATH=" + dir, "TEMP=" + dir, "TMP=" + dir, "HOME=" + dir, "USERPROFILE=" + dir,
		"APPDATA=" + dir, "LOCALAPPDATA=" + dir, "LANG=C.UTF-8", "NO_COLOR=1",
	}
	// Do not mix CLI logs or progress lines with the transcript.
	e = cmd.Run()
	if run.Err() != nil {
		return run.Err()
	}
	if e != nil {
		return errToolRun
	}
	return nil
}

func (w *taskDir) speechResult(ctx context.Context, id string) (out station.TaskResult, err error) {
	fd, st, e := openCopySource(w.root, "transcript.txt")
	if e != nil {
		return out, errToolRun
	}
	text, e := modelText(fd)
	if ce := checkedClose(fd, st); ce != nil {
		return out, ce
	}
	if e == errEmptyModelText {
		return out, errNoSpeech
	}
	if e != nil {
		return out, e
	}
	return w.files.stageResult(ctx, "成果/transcript-"+id+".txt", 1<<20, func(dst io.Writer) error { _, e := dst.Write(text); return e })
}

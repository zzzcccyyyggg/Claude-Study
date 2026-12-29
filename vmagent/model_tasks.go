package vmagent

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
	"wscompute/station"
)

var (
	errEmptyModelText = fileFailure("format", "没有识别到有效的文字")
	errModelScale     = fileFailure("format", "模型放大需要 JPG 或 PNG，最多 262144 个输入像素、64 MiB")
	errModelOCR       = fileFailure("format", "OCR 需要清晰的 JPG 或 PNG 印刷文字图片")
	errModelSpeech    = fileFailure("badaudio", "转录需要含第一条音轨的 MP4、M4A、MP3、FLAC 或 WAV，最长 10 分钟、至多 512 MiB")
)

// Only the installed tools directory is considered. Never read a model
// from a user-selected task path, run a downloader or emit needtool.
func (w *taskDir) readModel(task, name string) ([]byte, error) {
	var pin station.ToolPin
	for _, p := range station.ToolPlan(task, false) {
		if p.File == name {
			pin = p
		}
	}
	if pin.Size <= 0 || pin.Size > 4<<20 {
		return nil, errToolChanged
	}
	missing := fileFailure("unsupported", "本地缺少已校验模型 "+name)
	if w.tools == nil {
		return nil, missing
	}
	v, e := w.tools.checked("mutool.exe")
	if e != nil {
		return nil, e
	}
	dir, e := os.OpenRoot(filepath.Dir(v.file))
	if e != nil {
		return nil, errToolChanged
	}
	defer dir.Close()
	if _, e := dir.Lstat(name); os.IsNotExist(e) {
		return nil, missing
	}
	fd, st, e := openCopySource(dir, name)
	if e != nil {
		return nil, errToolChanged
	}
	raw, e := io.ReadAll(io.LimitReader(fd, pin.Size+1))
	if ce := checkedClose(fd, st); ce != nil || e != nil || !pin.Verify(bytes.NewReader(raw), false) {
		return nil, errToolChanged
	}
	return raw, nil
}

func modelImage(raw []byte, scale bool) (image.Image, error) {
	maxPixels, invalid := 16777216, errModelOCR
	if scale {
		maxPixels, invalid = 262144, errModelScale
	}
	cfg, format, e := image.DecodeConfig(bytes.NewReader(raw))
	if e != nil || format != "jpeg" && format != "png" || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxPixels/cfg.Height {
		return nil, invalid
	}
	img, actual, e := image.Decode(bytes.NewReader(raw))
	if e != nil || actual != format || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return nil, invalid
	}
	return img, nil
}

func modelText(r io.Reader) ([]byte, error) {
	data, e := io.ReadAll(io.LimitReader(r, (1<<20)+1))
	if e != nil {
		return nil, e
	}
	if len(data) > 1<<20 {
		return nil, fileFailure("format", "识别文字超过 1 MiB")
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, fileFailure("format", "识别文字无效")
	}
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if len(data) == 0 {
		return nil, errEmptyModelText
	}
	return data, nil
}

func (w *taskDir) modelOCR(ctx context.Context, id, name string, input []byte) (out station.TaskResult, err error) {
	data, e := w.readModel("OCR文字识别", "chi_sim.traineddata")
	if e != nil {
		return out, e
	}
	if e = w.root.WriteFile("chi_sim.traineddata", data, 0600); e != nil {
		return out, e
	}
	if e = w.root.WriteFile(name, input, 0600); e != nil {
		return out, e
	}
	args := []string{"draw", "-F", "ocr.txt", "-o", "out.txt", "-t", "chi_sim", "-d", ".", "-r", "144", "-w", "4096", "-h", "4096", name, "1"}
	if _, _, e = w.execute(ctx, "mutool.exe", args, nil, 2*time.Minute); e != nil {
		return out, e
	}
	fd, st, e := openCopySource(w.root, "out.txt")
	if e != nil {
		return out, errToolRun
	}
	text, e := modelText(fd)
	if ce := checkedClose(fd, st); ce != nil {
		return out, ce
	}
	if e != nil {
		return out, e
	}
	return w.files.stageResult(ctx, "成果/ocr-"+id+".txt", 1<<20, func(dst io.Writer) error { _, e := dst.Write(text); return e })
}

// PCM is limited after decoding. A 601 s FFmpeg limit exposes a first
// sample past ten minutes instead of silently truncating a longer input.
func speechHeader(n int64) ([]byte, error) {
	if n <= 0 || n%2 != 0 || n > 16000*2*600 {
		return nil, errModelSpeech
	}
	b := waveHeader(0)
	le := binary.LittleEndian
	le.PutUint32(b[4:], uint32(n)+36)
	le.PutUint16(b[22:], 1)
	le.PutUint32(b[24:], 16000)
	le.PutUint32(b[28:], 32000)
	le.PutUint16(b[32:], 2)
	le.PutUint32(b[40:], uint32(n))
	return b, nil
}
func (w *taskDir) speechWave(ctx context.Context) error {
	fd, st, e := openCopySource(w.root, "audio.pcm")
	if e != nil {
		return errModelSpeech
	}
	defer fd.Close()
	header, e := speechHeader(st.Size())
	if e != nil {
		return e
	}
	dst, e := w.root.OpenFile("audio.wav", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	if _, e = dst.Write(header); e == nil {
		_, e = io.CopyN(&taskWriter{ctx: ctx, w: dst, max: st.Size()}, fd, st.Size())
	}
	if ce := dst.Close(); e == nil {
		e = ce
	}
	return e
}
func (w *taskDir) prepareSpeech(ctx context.Context, logical, name string) error {
	if w.tools == nil {
		f, st, e := w.files.input(logical, 512<<20)
		if e != nil {
			return e
		}
		if e = checkedClose(f, st); e != nil {
			return e
		}
		return fileFailure("unsupported", "离线环境未接入 ffmpeg.exe、whisper-cli.exe、ggml-small-q5_1.bin")
	}
	if _, e := w.copyIn(ctx, logical, name, 512<<20); e != nil {
		return e
	}
	a := ffInput(ffBase(), name, -1)
	a = append(a, "-map", "0:a:0", "-vn", "-sn", "-dn", "-ar", "16000", "-ac", "1", "-t", "601", "-c:a", "pcm_s16le", "-f", "s16le", "audio.pcm")
	if _, _, e := w.execute(ctx, "ffmpeg.exe", a, nil, 2*time.Minute); e != nil {
		if e == errToolRun {
			return errModelSpeech
		}
		return e
	}
	if e := w.speechWave(ctx); e != nil {
		return e
	}
	return w.requireSpeech(ctx)
}

func (w *taskDir) modelTask(ctx context.Context, id string, q station.TaskRequest) (out station.TaskResult, err error) {
	if e := ctx.Err(); e != nil {
		return out, e
	}
	name := "input" + strings.ToLower(path.Ext(q.Args[0]))
	switch q.Task {
	case "语音转文字":
		if e := w.prepareSpeech(ctx, q.Args[0], name); e != nil {
			return out, e
		}
		if e := w.runSpeech(ctx, q.Args); e != nil {
			return out, e
		}
		return w.speechResult(ctx, id)
	case "OCR文字识别", "图片放大":
		raw, e := w.readSmall(ctx, q.Args[0], 64<<20)
		if e != nil {
			return out, e
		}
		scale := q.Task == "图片放大"
		img, e := modelImage(raw, scale)
		if e != nil {
			return out, e
		}
		if e = ctx.Err(); e != nil {
			return out, e
		}
		if scale {
			return w.upscale(ctx, id, img, exifOrientation(raw))
		}
		return w.modelOCR(ctx, id, name, raw)
	}
	return out, errFolderRequest
}

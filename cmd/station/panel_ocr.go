package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"wscompute/station"
	"wscompute/wxbridge"
)

type localOCR struct {
	python, script, packages, tmp string
	worker                        *lineWorker
}

func runOCRPanel(args []string) error {
	if len(args) == 4 && (args[0] == "store" || args[0] == "empty-store") && args[1] != "" {
		return runOCRConfigured(args[2:], args[1], args[0] == "empty-store")
	}
	return runOCRConfigured(args, "", false)
}
func runOCRConfigured(args []string, dir string, empty bool) error {
	demo := len(args) > 0 && args[0] == "demo"
	if demo {
		args = args[1:]
	}
	if len(args) != 2 || !filepath.IsAbs(args[0]) || !filepath.IsAbs(args[1]) {
		return errors.New("usage: station -offline-panel-ocr [demo] ABS_PYTHON ABS_PACKAGES")
	}
	// Only local startup arguments choose the interpreter and packages.
	// The browser cannot provide a filename, command or model location.
	script, err := filepath.Abs(filepath.Join("scripts", "panel_ocr.py"))
	if err != nil {
		return errWorker
	}
	for _, name := range []string{args[0], args[1], script} {
		if strings.HasPrefix(strings.ReplaceAll(name, "\\", "/"), "//") {
			return errors.New("识别仅支持本地路径")
		}
	}
	for _, name := range []string{args[0], script} {
		if s, e := os.Stat(name); e != nil || !s.Mode().IsRegular() {
			return errors.New("请在源码根目录指定已安装的 Python")
		}
	}
	if s, e := os.Stat(args[1]); e != nil || !s.IsDir() {
		return errors.New("本机 OCR 依赖目录无效")
	}
	tmp, e := os.MkdirTemp("", "wscompute-ocr-*")
	if e != nil {
		return errWorker
	}
	defer os.RemoveAll(tmp)
	engine := &localOCR{python: args[0], script: script, packages: args[1], tmp: tmp}
	if !engine.start(context.Background()) {
		return errors.New("本机 OCR 初始化失败，请核对本地依赖和模型")
	}
	defer func() { engine.worker.close() }()
	if dir != "" {
		return serveStoredPanel(dir, empty, engine)
	}
	return servePanelWithOCR(demo, engine)
}

func (o *localOCR) start(ctx context.Context) bool {
	if o.worker.connected() {
		return true
	}
	o.worker.close()
	cmd := exec.Command(o.python, "-I", "-S", "-B", "-X", "utf8", o.script, "--packages", o.packages)
	cmd.Dir = o.tmp
	path := filepath.Dir(o.python)
	cmd.Env = []string{"TEMP=" + o.tmp, "TMP=" + o.tmp, "TMPDIR=" + o.tmp, "HOME=" + o.tmp, "OMP_NUM_THREADS=1", "OPENBLAS_NUM_THREADS=1"}
	if runtime.GOOS == "windows" {
		root := os.Getenv("SystemRoot")
		cmd.Env = append(cmd.Env, "SystemRoot="+root, "WINDIR="+root)
		path = strings.Join([]string{filepath.Join(root, "System32"), path}, string(os.PathListSeparator))
	}
	cmd.Env = append(cmd.Env, "PATH="+path)
	w, e := startLines(cmd, (512<<10)+1)
	if e != nil {
		return false
	}
	init, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var hello struct {
		Ready bool `json:"ready"`
	}
	if w.call(init, nil, &hello) != nil || !hello.Ready {
		w.close()
		return false
	}
	o.worker = w
	return true
}

type ocrResult struct {
	Header []wxbridge.OCRLine `json:"header"`
	Lines  []wxbridge.OCRLine `json:"lines"`
	Group  bool               `json:"group"`
	Error  string             `json:"error,omitempty"`
}

func (p *localPanel) recognize(ctx context.Context, raw []byte) (*ocrResult, string) {
	var in struct {
		PNG   []byte `json:"png"`
		Group bool   `json:"group"`
	}
	if station.DecodeStrict(raw, &in) != nil || len(in.PNG) == 0 || len(in.PNG) > 2<<20 {
		return nil, "OCR_INPUT"
	}
	cal := p.z.activeCalibration()
	if cal == nil || p.z.wechat == nil || !p.z.ingressReady() || p.z.wechat.Mode() != "auto" {
		return nil, "OCR_LAYOUT"
	}
	img, e := decodeChatPNG(in.PNG)
	if e != nil {
		return nil, "OCR_IMAGE"
	}
	size := img.Bounds().Size()
	view, e := cal.Prepare(wxbridge.CalibrationWindow{W: size.X, H: size.Y})
	if e != nil {
		return nil, "OCR_LAYOUT"
	}
	q := row{"window": view.Window, "title_bbox": view.TitleBox, "msg_bbox": view.MessageBox, "group": in.Group, "png": in.PNG}
	if !p.ocr.start(ctx) {
		return nil, "OCR_UNAVAILABLE"
	}
	wait, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var out ocrResult
	if p.ocr.worker.call(wait, q, &out) != nil {
		return nil, "OCR_UNAVAILABLE"
	}
	switch out.Error {
	case "":
	case "OCR_NO_TITLE", "OCR_LAYOUT", "OCR_IMAGE", "OCR_INPUT":
		return nil, out.Error
	default:
		return nil, "OCR_FAILED"
	}
	// Recognition is a preview. Validate the same geometry as observe, but
	// never commit a baseline or route a message until separately requested.
	if out.Group != in.Group || len(out.Header) == 0 || out.Lines == nil {
		return nil, "OCR_FAILED"
	}
	if _, _, err := wxbridge.ReadChat(img, cal.Layout(), out.Header, out.Lines, in.Group); err != nil {
		return nil, "OCR_FAILED"
	}
	return &out, ""
}

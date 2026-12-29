package vmagent

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"
	"wscompute/station"
)

func TestModelTasksRejectWithoutPublishing(t *testing.T) {
	f := newTestFolder(t, 4<<20)
	ctx := context.Background()
	var pic bytes.Buffer
	if e := png.Encode(&pic, image.NewGray(image.Rect(0, 0, 2, 2))); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		task, src string
		input     []byte
		want      string
	}{
		{"OCR文字识别", "素材/ocr.png", pic.Bytes(), "chi_sim.traineddata"},
		{"图片放大", "素材/scale.png", pic.Bytes(), "super-resolution-10.onnx"},
		{"OCR文字识别", "素材/bad.jpg", pic.Bytes()[:30], "OCR"},
		{"图片放大", "素材/bad.png", []byte("x"), "262144"},
		{"语音转文字", "素材/空白.wav", waveHeader(0), "whisper-cli.exe"},
	} {
		if e := f.desktop.WriteFile(tc.src, tc.input, 0600); e != nil {
			t.Fatal(e)
		}
		out, e := f.externalTask(ctx, "q", station.TaskRequest{Task: tc.task, Args: []string{tc.src}})
		if out.Output != nil || e == nil || !strings.Contains(e.Error(), tc.want) {
			t.Fatal(tc.task, out, e)
		}
	}
	q := station.TaskRequest{Task: "语音转文字", Args: []string{"素材/空白.wav", "-m"}}
	if _, e := f.externalTask(ctx, "q", q); e != errFolderRequest {
		t.Fatal(e)
	}
	q.Args[1] = "auto"
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := f.externalTask(cancelled, "q", q); e != context.Canceled {
		t.Fatal(e)
	}
	if f.AddedBytes() != 0 {
		t.Fatal("unexpected quota charge")
	}
	if names, e := f.parts.Open("."); e != nil {
		t.Fatal(e)
	} else {
		defer names.Close()
		dirs, e := names.Readdirnames(-1)
		if e != nil || len(dirs) != 0 {
			t.Fatal(dirs, e)
		}
	}
}

func TestModelLimitsAndText(t *testing.T) {
	var pic bytes.Buffer
	if e := png.Encode(&pic, image.NewGray(image.Rect(0, 0, 513, 512))); e != nil {
		t.Fatal(e)
	}
	if _, e := modelImage(pic.Bytes(), true); e != errModelScale {
		t.Fatal(e)
	}
	if _, e := modelImage(pic.Bytes(), false); e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"", "\ufeff \r\n", "a\x00b", "\xff", strings.Repeat("a", 1<<20+1)} {
		if _, e := modelText(strings.NewReader(s)); e == nil {
			t.Fatal("invalid text accepted")
		}
	}
	text, e := modelText(strings.NewReader("\ufeff \n中文\n 第二行 \r\n"))
	if e != nil || string(text) != "中文\n 第二行" {
		t.Fatal(string(text), e)
	}
}

func TestModelSpeechPCM(t *testing.T) {
	for _, n := range []int64{-1, 0, 3, 19200002} {
		if _, e := speechHeader(n); e != errModelSpeech {
			t.Fatal(n, e)
		}
	}
	header, e := speechHeader(19200000)
	le := binary.LittleEndian
	if e != nil || len(header) != 44 || le.Uint32(header[4:]) != 19200036 || le.Uint32(header[40:]) != 19200000 || le.Uint16(header[22:]) != 1 || le.Uint32(header[24:]) != 16000 || le.Uint32(header[28:]) != 32000 || le.Uint16(header[32:]) != 2 || le.Uint16(header[34:]) != 16 {
		t.Fatal(header, e)
	}
	f := newTestFolder(t, 1<<20)
	w, e := f.workspace()
	if e != nil {
		t.Fatal(e)
	}
	defer w.close()
	pcm := []byte{0, 0, 1, 0, 255, 255}
	if e = w.root.WriteFile("audio.pcm", pcm, 0600); e != nil {
		t.Fatal(e)
	}
	if e = w.speechWave(context.Background()); e != nil {
		t.Fatal(e)
	}
	b, e := w.root.ReadFile("audio.wav")
	if e != nil || len(b) != 50 || !bytes.Equal(b[44:], pcm) || le.Uint32(b[40:]) != 6 {
		t.Fatal(b, e)
	}
}

func TestESPCNDigestAndConvolution(t *testing.T) {
	for _, raw := range [][]byte{nil, make([]byte, 240078)} {
		if _, e := espcnLayers(raw); e != errToolChanged {
			t.Fatal("unverified model accepted", e)
		}
	}
	// A tiny integer-valued kernel checks layout, padding, bias and ReLU.
	layer := espcnLayer{in: 2, out: 1, kernel: 3, bias: []float32{-8}, weights: make([]float32, 18)}
	layer.weights[4], layer.weights[5], layer.weights[9+7] = 1, 2, 3
	src := []float32{1, 2, 3, 4, 5, 6, 7, 8}
	for _, relu := range []bool{false, true} {
		got, e := layer.apply(context.Background(), src, 2, 2, relu)
		want := []float32{18, 18, 3, -4}
		if relu {
			want[3] = 0
		}
		if e != nil || !slices.Equal(got, want) {
			t.Fatal(got, want, e)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := layer.apply(ctx, src, 2, 2, false); e != context.Canceled {
		t.Fatal(e)
	}
}

func TestESPCNTilesAndSubpixels(t *testing.T) {
	p := []byte{0, 90, 180, 255}
	if srColor(p, 2, 2, 0, 0, 0, 0) != 0 || srColor(p, 2, 2, 0, 0, 2, 1) != 30 || srColor(p, 2, 2, 0, 0, 2, 2) != 88 || srColor(p, 2, 2, 1, 1, 1, 1) != 255 {
		t.Fatal("chroma interpolation")
	}
	// Check channel-to-subpixel order and continuity on both sides of
	// a tile boundary with an isolated one-pixel convolution.
	src := image.NewNRGBA(image.Rect(0, 0, 130, 1))
	for x := 0; x < 130; x++ {
		src.SetNRGBA(x, 0, color.NRGBA{R: byte(x), G: byte(x), B: byte(x), A: 255})
	}
	l := espcnLayer{in: 1, out: 9, kernel: 1, bias: make([]float32, 9), weights: make([]float32, 9)}
	for i := range l.weights {
		l.weights[i] = 1
		l.bias[i] = float32(i) / 255
	}
	for _, orientation := range []int{1, 6} {
		dst, e := upscaleESPCN(context.Background(), src, orientation, []espcnLayer{l})
		if e != nil {
			t.Fatal(e)
		}
		for x := 0; x < 130; x++ {
			for k := 0; k < 9; k++ {
				a, b := x*3, 0
				if orientation == 6 {
					a, b = b, a
				}
				got := dst.NRGBAAt(a+k%3, b+k/3)
				if got.R != byte(x+k) || got.R != got.G || got.R != got.B || got.A != 255 {
					t.Fatal(orientation, x, k, got)
				}
			}
		}
	}
}

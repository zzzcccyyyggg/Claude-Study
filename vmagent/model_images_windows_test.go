//go:build windows && amd64 && stationmodels

package vmagent

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"wscompute/station"
)

func TestWindowsModelImages(t *testing.T) {
	dir := os.Getenv("WSCOMPUTE_MODEL_TOOLS")
	if !filepath.IsAbs(dir) {
		t.Fatal("WSCOMPUTE_MODEL_TOOLS must be an absolute local directory")
	}
	f := newTestFolder(t, 64<<20)
	if err := f.UseWindowsTools(dir); err != nil {
		t.Fatal(err)
	}
	const id = "abcdefghijklmnopqrstuvwx23"
	run := func(t *testing.T, task, name, want string, input []byte) []byte {
		t.Helper()
		src := "素材/" + name
		if err := f.desktop.WriteFile(src, input, 0600); err != nil {
			t.Fatal(err)
		}
		result, err := f.externalTask(t.Context(), id, station.TaskRequest{Task: task, Args: []string{src}})
		if err != nil {
			t.Fatal(err)
		}
		defer result.Finish(false)
		out := result.Output
		if out == nil || out.Path != "成果/"+want || out.Bytes <= 0 {
			t.Fatalf("unexpected output %+v", out)
		}
		if _, err = f.desktop.Stat(out.Path); !os.IsNotExist(err) {
			t.Fatalf("result visible before commit or stat failed: %v", err)
		}
		if err = result.Finish(true); err != nil {
			t.Fatal(err)
		}
		data, err := f.desktop.ReadFile(out.Path)
		if err != nil || int64(len(data)) != out.Bytes {
			t.Fatalf("reading %s: %d bytes, want %d, error %v", out.Path, len(data), out.Bytes, err)
		}
		return data
	}

	t.Run("ESPCN", func(t *testing.T) {
		grid := image.NewGray(image.Rect(0, 0, 224, 224))
		for y := 0; y < 224; y++ {
			for x := 0; x < 224; x++ {
				grid.Pix[y*grid.Stride+x] = byte(x*11 + y*31 + (x/13^y/23)*23)
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, grid); err != nil {
			t.Fatal(err)
		}
		data := run(t, "图片放大", "grid.png", "upscale-"+id+".png", buf.Bytes())
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if got := img.Bounds(); got != image.Rect(0, 0, 672, 672) {
			t.Fatal("unexpected scaled bounds", got)
		}
		// ONNX Runtime 1.30.0 CPU, super-resolution-10.onnx, float32 input
		// grid/255. Round and clamp output*255 to bytes. Check all subpixel
		// phases, image corners, and both sides of the x/y=384 tile seams.
		patches := []struct {
			x, y int
			want [9]byte
		}{
			{0, 0, [9]byte{8, 8, 7, 10, 25, 23, 25, 28, 28}},
			{669, 0, [9]byte{40, 40, 38, 51, 59, 46, 57, 60, 43}},
			{0, 669, [9]byte{177, 203, 215, 167, 188, 200, 153, 162, 166}},
			{669, 669, [9]byte{183, 189, 152, 180, 185, 152, 143, 148, 133}},
			{111, 270, [9]byte{113, 118, 126, 132, 135, 142, 170, 173, 179}},
			{381, 382, [9]byte{236, 255, 255, 204, 196, 219, 135, 52, 45}},
			{384, 382, [9]byte{255, 255, 225, 242, 236, 159, 89, 117, 102}},
			{383, 385, [9]byte{0, 0, 17, 0, 0, 0, 8, 47, 52}},
			{362, 180, [9]byte{99, 100, 108, 114, 113, 124, 121, 125, 127}},
			{146, 383, [9]byte{155, 23, 0, 84, 51, 22, 24, 50, 47}},
			{383, 572, [9]byte{153, 152, 160, 170, 183, 179, 181, 191, 180}},
		}
		for _, p := range patches {
			for i, want := range p.want {
				x, y := p.x+i%3, p.y+i/3
				r, g, b, a := img.At(x, y).RGBA()
				diff := int(r>>8) - int(want)
				if r != g || g != b || a != 65535 || diff < -1 || diff > 1 {
					t.Fatalf("pixel (%d,%d) RGBA %d,%d,%d,%d, want opaque gray %d ±1",
						x, y, r>>8, g>>8, b>>8, a>>8, want)
				}
			}
		}
	})

	t.Run("OCR", func(t *testing.T) {
		w, err := f.workspace()
		if err != nil {
			t.Fatal(err)
		}
		defer w.close()
		const html = `<html lang="zh-CN"><head><meta charset="UTF-8"></head><body style="font: 25pt serif;"><p>文字识别测试</p><p>文件编号 123456</p></body></html>`
		if err = w.root.WriteFile("ocr.html", []byte(html), 0600); err != nil {
			t.Fatal(err)
		}
		args := []string{"draw", "-F", "png", "-o", "scan.png", "-r", "120", "-W", "395", "-H", "220", "ocr.html", "1"}
		if _, _, err = w.execute(t.Context(), "mutool.exe", args, nil, time.Minute); err != nil {
			t.Fatal(err)
		}
		scan, err := w.root.ReadFile("scan.png")
		if err != nil {
			t.Fatal(err)
		}
		data := run(t, "OCR文字识别", "scan.png", "ocr-"+id+".txt", scan)
		text := strings.Join(strings.Fields(string(data)), "")
		if text != "文字识别测试文件编号123456" {
			t.Fatalf("unexpected OCR text %q", text)
		}
	})
}

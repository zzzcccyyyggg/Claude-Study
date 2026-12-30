package vmagent

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"wscompute/station"
)

// Build the scan lines by hand to exercise row padding, vertical order and
// BGR channel order independently of the decoder. The 32-bit V3 fixture has
// a zero padding byte, while V4 has an explicit alpha mask.
func imageFormatsBMP(bits int, topDown, alpha bool) []byte {
	const width, height = 5, 3
	header := 40
	if alpha {
		header = 108
	}
	start := 14 + header
	stride := (width*bits + 31) / 32 * 4
	b := make([]byte, start+height*stride)
	copy(b, "BM")
	word := func(at int, value int) { binary.LittleEndian.PutUint32(b[at:], uint32(value)) }
	word(2, len(b))
	word(10, start)
	word(14, header)
	word(18, width)
	word(22, height)
	if topDown {
		word(22, -height)
	}
	b[26], b[28] = 1, byte(bits)
	word(34, height*stride)
	if alpha {
		word(30, 3)
		copy(b[54:], []byte{0, 0, 255, 0, 0, 255, 0, 0, 255, 0, 0, 0, 0, 0, 0, 255})
	}
	for y := range height {
		row := height - 1 - y
		if topDown {
			row = y
		}
		for x := range width {
			p := start + row*stride + x*(bits/8)
			b[p], b[p+1], b[p+2] = 150, byte(y*50), byte(20+x*30)
			if alpha {
				b[p+3] = 128
			}
		}
	}
	return b
}

func imageFormatsHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Constant 3x2 samples from the locally generated wxbridge WebP fixtures.
// The same VP8 frame is tested with and without its ALPH chunk.
const (
	formatsVP8Frame = "56503820240000007001009d012a03000200014026258c027401400000fefc378b565a88723e309a48ec0000"
	formatsVP8      = "524946463000000057454250" + formatsVP8Frame
	formatsVP8X     = "524946465200000057454250565038580a00000010000000020000010000414c50480700000000c8c8c8c8c8c800" + formatsVP8Frame
	formatsVP8L     = "524946461e000000574542505650384c110000002f0240001007508a2214a5c88188e87f0000"
)

func imageFormatsSubmit(t *testing.T, j *FixedJobs, name string, b []byte, task string, args ...string) station.JobInfo {
	t.Helper()
	src := "素材/" + name
	if err := j.folder.desktop.WriteFile(src, b, 0600); err != nil {
		t.Fatal(err)
	}
	r, err := j.submit(station.TaskRequest{Task: task, Args: append([]string{src}, args...)})
	if err != nil {
		t.Fatal(err)
	}
	return waitFixed(t, r)
}

func imageFormatsRead(t *testing.T, j *FixedJobs, info station.JobInfo, suffix string, w, h int) image.Image {
	t.Helper()
	if info.State != "done" || info.Output == nil || info.Output.Path != "成果/image-"+info.ID+"."+suffix {
		t.Fatalf("expected .%s result, got %+v", suffix, info)
	}
	b, err := j.folder.desktop.ReadFile(info.Output.Path)
	if err != nil || int64(len(b)) != info.Output.Bytes {
		t.Fatal(err, len(b), info.Output)
	}
	im, format, err := image.Decode(bytes.NewReader(b))
	if suffix == "jpg" {
		suffix = "jpeg"
	}
	if err != nil || format != suffix || im.Bounds() != image.Rect(0, 0, w, h) {
		t.Fatalf("expected %s %dx%d, got %s, %v", suffix, w, h, format, err)
	}
	return im
}

func imageFormatsPixel(t *testing.T, im image.Image, x, y int, want color.NRGBA, tolerance int) {
	t.Helper()
	got := color.NRGBAModel.Convert(im.At(x, y)).(color.NRGBA)
	close := func(a, b byte) bool { return int(a)-int(b) <= tolerance && int(b)-int(a) <= tolerance }
	if !close(got.R, want.R) || !close(got.G, want.G) || !close(got.B, want.B) || got.A != want.A {
		t.Fatalf("(%d,%d) got %+v, want %+v (RGB tolerance %d)", x, y, got, want, tolerance)
	}
}

func TestImageFormatsBMP(t *testing.T) {
	for _, tc := range []struct {
		name    string
		bits    int
		topDown bool
		alpha   bool
	}{
		{"RGB24", 24, false, false}, {"RGB24TopDown", 24, true, false},
		{"RGBX32", 32, false, false}, {"RGBX32TopDown", 32, true, false},
		{"RGBA32", 32, false, true}, {"RGBA32TopDown", 32, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := NewFixedJobs(newTestFolder(t, -1), 1)
			defer j.Close()
			src := imageFormatsBMP(tc.bits, tc.topDown, tc.alpha)
			a := byte(255)
			if tc.alpha {
				a = 128
			}
			job := imageFormatsSubmit(t, j, "图.BMP", src, "图片改尺寸", "16")
			im := imageFormatsRead(t, j, job, "png", 5, 3)
			imageFormatsPixel(t, im, 0, 0, color.NRGBA{20, 0, 150, a}, 0)
			imageFormatsPixel(t, im, 4, 2, color.NRGBA{140, 100, 150, a}, 0)
			job = imageFormatsSubmit(t, j, "图.BMP", src, "图片裁剪", "2", "1", "3", "2")
			im = imageFormatsRead(t, j, job, "png", 3, 2)
			imageFormatsPixel(t, im, 0, 0, color.NRGBA{80, 50, 150, a}, 0)
			imageFormatsPixel(t, im, 2, 1, color.NRGBA{140, 100, 150, a}, 0)
			if tc.alpha {
				// Force every alpha byte to zero, keeping non-white RGB.
				for i := 14 + 108 + 3; i < len(src); i += 4 {
					src[i] = 0
				}
				job = imageFormatsSubmit(t, j, "透.bmp", src, "图片转格式", "jpg")
				im = imageFormatsRead(t, j, job, "jpg", 5, 3)
				imageFormatsPixel(t, im, 3, 1, color.NRGBA{255, 255, 255, 255}, 2)
			}
		})
	}
}

func TestImageFormatsWebP(t *testing.T) {
	for _, tc := range []struct {
		name, hex string
		alpha     byte
		tolerance int
	}{
		{"VP8", formatsVP8, 255, 3},
		{"VP8XAlpha", formatsVP8X, 200, 3},
		{"VP8LAlpha", formatsVP8L, 200, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := NewFixedJobs(newTestFolder(t, -1), 1)
			defer j.Close()
			src := imageFormatsHex(t, tc.hex)
			run := func(task string, args ...string) station.JobInfo {
				t.Helper()
				return imageFormatsSubmit(t, j, "图.WeBp", src, task, args...)
			}
			want := color.NRGBA{8, 20, 40, tc.alpha}
			im := imageFormatsRead(t, j, run("图片改尺寸", "16"), "png", 3, 2)
			imageFormatsPixel(t, im, 2, 1, want, tc.tolerance)
			im = imageFormatsRead(t, j, run("图片裁剪", "1", "0", "2", "1"), "png", 2, 1)
			imageFormatsPixel(t, im, 0, 0, want, tc.tolerance)
			im = imageFormatsRead(t, j, run("图片转格式", "PNG"), "png", 3, 2)
			imageFormatsPixel(t, im, 1, 0, want, tc.tolerance)
			im = imageFormatsRead(t, j, run("图片转格式", "JpEg"), "jpg", 3, 2)
			if tc.alpha == 200 {
				want = color.NRGBA{61, 71, 86, 255}
			}
			imageFormatsPixel(t, im, 0, 1, want, 5)
		})
	}
}

func TestImageFormatsScaledWebP(t *testing.T) {
	j := NewFixedJobs(newTestFolder(t, -1), 1)
	defer j.Close()
	// This VP8L has single-symbol channels. Only the canvas dimensions
	// change when representing a larger raster of the same constant color.
	src := imageFormatsHex(t, formatsVP8L)
	binary.LittleEndian.PutUint32(src[21:], 31|15<<14|1<<28)
	job := imageFormatsSubmit(t, j, "缩放.webp", src, "图片改尺寸", "16")
	im := imageFormatsRead(t, j, job, "png", 16, 8)
	imageFormatsPixel(t, im, 15, 7, color.NRGBA{8, 20, 40, 200}, 2)
	binary.LittleEndian.PutUint32(src[21:], 4096|4095<<14|1<<28)
	job = imageFormatsSubmit(t, j, "超限.webp", src, "图片改尺寸", "16")
	if job.State != "failed" || job.Message != taskError(errImage) || job.Output != nil {
		t.Fatal("accepted oversized input with small output", job)
	}
}

func TestImageFormatsPNGAndJPEG(t *testing.T) {
	j := NewFixedJobs(newTestFolder(t, -1), 1)
	defer j.Close()
	canvas := image.NewNRGBA(image.Rect(0, 0, 32, 16))
	for y := range 16 {
		for x := range 32 {
			canvas.SetNRGBA(x, y, color.NRGBA{128, 48, 96, 255})
		}
	}
	var jpg, p bytes.Buffer
	if err := jpeg.Encode(&jpg, canvas, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	// APP1 IFD0 orientation 6 makes the 32x16 JPEG display as 16x32.
	exif := imageFormatsHex(t, "ffe1002245786966000049492a0008000000010012010300010000000600000000000000")
	rotated := bytes.Join([][]byte{jpg.Bytes()[:2], exif, jpg.Bytes()[2:]}, nil)
	photo := imageFormatsSubmit(t, j, "相片.JPEG", rotated, "图片改尺寸", "16")
	im := imageFormatsRead(t, j, photo, "jpg", 8, 16)
	imageFormatsPixel(t, im, 4, 7, color.NRGBA{128, 48, 96, 255}, 5)
	photo = imageFormatsSubmit(t, j, "相片.jpg", rotated, "图片裁剪", "0", "24", "16", "8")
	imageFormatsRead(t, j, photo, "jpg", 16, 8)
	photo = imageFormatsSubmit(t, j, "相片.jpeg", rotated, "图片转格式", "png")
	imageFormatsRead(t, j, photo, "png", 16, 32)
	for y := range 16 {
		for x := range 16 {
			canvas.SetNRGBA(x, y, color.NRGBA{255, 0, 0, 0})
		}
	}
	if err := png.Encode(&p, canvas); err != nil {
		t.Fatal(err)
	}
	pic := imageFormatsSubmit(t, j, "图.PNG", p.Bytes(), "图片改尺寸", "16")
	im = imageFormatsRead(t, j, pic, "png", 16, 8)
	if _, _, _, a := im.At(1, 2).RGBA(); a != 0 {
		t.Fatal("PNG alpha lost")
	}
	imageFormatsPixel(t, im, 12, 2, color.NRGBA{128, 48, 96, 255}, 0)
	pic = imageFormatsSubmit(t, j, "图.PNG", p.Bytes(), "图片转格式", "jpg")
	im = imageFormatsRead(t, j, pic, "jpg", 32, 16)
	imageFormatsPixel(t, im, 3, 4, color.NRGBA{255, 255, 255, 255}, 3)
}

func TestImageFormatsInvalidContent(t *testing.T) {
	j := NewFixedJobs(newTestFolder(t, -1), 1)
	defer j.Close()
	bmp := imageFormatsBMP(24, false, false)
	webp := imageFormatsHex(t, formatsVP8L)
	for _, tc := range []struct {
		name string
		b    []byte
	}{
		{"a.png", bmp}, {"a.jpg", webp}, {"a.webp", bmp}, {"a.bmp", webp},
		{"short.bmp", bmp[:len(bmp)-1]}, {"short.webp", webp[:len(webp)-8]},
		{"bad.bmp", []byte("BM")}, {"bad.webp", []byte("RIFF....WEBP")},
	} {
		job := imageFormatsSubmit(t, j, tc.name, tc.b, "图片转格式", "png")
		if job.State != "failed" || job.Output != nil || job.Message != taskError(errImage) || j.folder.AddedBytes() != 0 {
			t.Fatal(tc.name, job)
		}
	}
}

func TestImageFormatsPixelLimit(t *testing.T) {
	j := NewFixedJobs(newTestFolder(t, -1), 1)
	defer j.Close()
	// Both headers describe a rectangle shorter than the requested crop.
	// The exact limit reaches the bounds check; the larger one must fail
	// before it. Neither probe needs a full-size raster or allocation.
	for _, width := range []int{4096, 4097} {
		header := imageFormatsBMP(24, false, false)[:54]
		binary.LittleEndian.PutUint32(header[18:], uint32(width))
		binary.LittleEndian.PutUint32(header[22:], 4096)
		job := imageFormatsSubmit(t, j, "大图.bmp", header, "图片裁剪", "0", "4096", "1", "1")
		want := "裁剪范围超过图像边界"
		if width > 4096 {
			want = taskError(errImage)
		}
		if job.State != "failed" || job.Message != want || job.Output != nil {
			t.Fatal(width, job)
		}
	}
}

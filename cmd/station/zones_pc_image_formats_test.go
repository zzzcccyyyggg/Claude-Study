package main

import (
	"bytes"
	"encoding/hex"
	"image"
	"image/color"
	"slices"
	"testing"
)

// A 2x2 bottom-up 24-bit BMP with one red, green, blue and white pixel,
// and the locally generated 3x2 translucent VP8L from TestPictureWebP.
func pcImageFormatSamples(t *testing.T) (labFile, labFile) {
	t.Helper()
	file := func(name, s string) labFile {
		raw, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return labFile{Name: name, Data: raw}
	}
	bmp := file("图.BmP", "424d4600000000000000360000002800000002000000020000000100180000000000"+
		"1000000000000000000000000000000000000000ff0000ffffff00000000ff00ff000000")
	webp := file("画.webp", "524946461e000000574542505650384c110000002f0240001007508a2214a5c88188e87f0000")
	return bmp, webp
}

func TestImageFormatsPCGateway(t *testing.T) {
	slot, err := openLocalSlot()
	if err != nil {
		t.Fatal(err)
	}
	defer slot.close()
	run := func(src labFile, op, suffix string, w, h int, opts ...string) (labFile, image.Image) {
		t.Helper()
		files := []labFile{src}
		argv := append([]string{"pc", "--站", "1", "run", op, nativeInput + src.Name}, opts...)
		c, err := parsePCCommand(argv, files)
		if err != nil || c.Op != "compute" || c.Task != op || c.Slot != 1 || c.Background || !slices.Equal(c.Params, opts) {
			t.Fatal(argv, c, err)
		}
		job, err := slot.run(t.Context(), c.Task, files, c.Params...)
		if err != nil || job.State != "done" || job.File == nil || job.File.Name != "image-"+job.ID+"."+suffix ||
			!slices.Contains(job.Trace, "put") || !slices.Contains(job.Trace, "run") || !slices.Contains(job.Trace, "get") {
			t.Fatal(argv, job, err)
		}
		im, format, err := image.Decode(bytes.NewReader(job.File.Data))
		if suffix == "jpg" {
			suffix = "jpeg"
		}
		if err != nil || format != suffix || im.Bounds() != image.Rect(0, 0, w, h) {
			t.Fatal(argv, format, err)
		}
		return *job.File, im
	}
	bmp, webp := pcImageFormatSamples(t)
	png, im := run(bmp, "图片裁剪", "png", 1, 1, "1", "0", "1", "1")
	if got := color.NRGBAModel.Convert(im.At(0, 0)); got != (color.NRGBA{0, 255, 0, 255}) {
		t.Fatal("wrong BMP row or channel", got)
	}
	run(png, "图片改尺寸", "png", 1, 1, "16")
	jpg, im := run(webp, "图片转格式", "jpg", 3, 2, "JpEg")
	p := color.NRGBAModel.Convert(im.At(1, 0)).(color.NRGBA)
	if p.R < 56 || p.R > 66 || p.G < 66 || p.G > 76 || p.B < 81 || p.B > 91 || p.A != 255 {
		t.Fatal("WebP alpha was not composited onto white", p)
	}
	run(jpg, "图片改尺寸", "jpg", 3, 2, "8192")
	run(bmp, "图片转格式", "jpg", 2, 2, "jpg")
	for _, src := range []labFile{bmp, webp} {
		if _, err := parsePCCommand([]string{"pc", "run", "图片转格式", nativeInput + src.Name, "webp"}, []labFile{src}); err == nil {
			t.Fatal("accepted WebP output")
		}
	}
	// Rejection by the worker is a terminal failure, distinct from losing the
	// response. It must reach the CLI without a download or a success status.
	job, err := slot.run(t.Context(), "图片转格式", []labFile{{Name: "错图.bmp", Data: webp.Data}}, "png")
	out := row{}
	if err != nil || job.State != "failed" || job.File != nil || slices.Contains(job.Trace, "get") ||
		!job.taskOutput(out, false) || out["exit_code"] != 1 || out["stdout"] == "" {
		t.Fatal("mislabelled attachment lost its failure receipt", job, err, out)
	}
}

func TestImageFormatsPCBridge(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":true}`, "")
	bmp, webp := pcImageFormatSamples(t)
	// The station supports BMP. The original private chat intake does not.
	rejected := f.send(inboundMsg("bmp", bmp.Name, string(bmp.Data), 0), "reply")
	if rejected["reason"] != "type" {
		t.Fatal(rejected)
	}
	sent := assistantPutTurn(f, "claude", webp)
	f.reject(pcObservation(sent, "run", "图片改尺寸", nativeInput+bmp.Name, "16"))
	launch := pcObservation(sent, "run", "图片裁剪", nativeInput+webp.Name, "1", "0", "2", "1", "--bg")
	id := f.send(launch, "submitted")["job"].(string)
	f.send(pcObservation(sent, "wait", id), "completed")
	name := "image-" + id + ".png"
	if e := assistantFolderLS(f, sent, 1, "成果", true, 1)[0]; e.Name != name || e.Size <= 0 {
		t.Fatal(e)
	}
	f.restart()
	finishGet(f, launch.ID)
	confirmTextReply(f, rejected)
	out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	file := out["attachment"].(*labFile)
	im, format, err := image.Decode(bytes.NewReader(file.Data))
	if err != nil || file.Name != name || format != "png" || im.Bounds() != image.Rect(0, 0, 2, 1) ||
		color.NRGBAModel.Convert(im.At(1, 0)) != (color.NRGBA{8, 20, 40, 200}) {
		t.Fatal(file.Name, format, err)
	}
	f.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
	f.reject(zoneInput{Op: "dispatch-peek"})
}

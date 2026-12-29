package wxbridge

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func pictureReject(t *testing.T, data []byte, ext string) {
	t.Helper()
	if out, changed := PreparePicture(data, ext); out != nil || changed {
		t.Fatalf("accepted invalid %s, %d bytes", ext, len(data))
	}
}

func picturePass(t *testing.T, data []byte, ext string) {
	t.Helper()
	old := bytes.Clone(data)
	out, changed := PreparePicture(data, ext)
	if out == nil || changed || !bytes.Equal(out, old) {
		t.Fatalf("%s was not passed through", ext)
	}
	out[0] ^= 1
	if !bytes.Equal(old, data) {
		t.Fatal("output aliases input")
	}
}

func picturePNGChunk(name string, data []byte) []byte {
	buf := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	buf = append(buf, name...)
	buf = append(buf, data...)
	return binary.BigEndian.AppendUint32(buf, crc32.ChecksumIEEE(buf[4:]))
}

func TestPicturePNG(t *testing.T) {
	im := image.NewNRGBA(image.Rect(0, 0, 7, 3))
	im.SetNRGBA(1, 2, color.NRGBA{9, 60, 90, 127})
	var raw bytes.Buffer
	if e := png.Encode(&raw, im); e != nil {
		t.Fatal(e)
	}
	base := raw.Bytes()
	data := bytes.Join([][]byte{base[:33], picturePNGChunk("tEXt", []byte("note\x00fixture-only")), base[33:]}, nil)
	out, changed := PreparePicture(data, "png")
	if !changed || bytes.Contains(out, []byte("fixture-only")) {
		t.Fatal("static metadata")
	}
	decoded, e := png.Decode(bytes.NewReader(out))
	if e != nil || decoded.Bounds() != im.Bounds() || decoded.At(1, 2) != im.At(1, 2) {
		t.Fatal(e)
	}
	pictureReject(t, data, "jpg")
	for _, cut := range []int{4, 8, 13, 24, 33, len(data) - 1} {
		pictureReject(t, data[:cut], "png")
	}
	data[42] ^= 0x08
	pictureReject(t, data, "png")
	actl := picturePNGChunk("acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0})
	frame := func(seq, w uint32) []byte {
		b := make([]byte, 26)
		binary.BigEndian.PutUint32(b, seq)
		binary.BigEndian.PutUint32(b[4:], w)
		binary.BigEndian.PutUint32(b[8:], 3)
		return picturePNGChunk("fcTL", b)
	}
	idat := base[33 : len(base)-12]
	fdat := picturePNGChunk("fdAT", append([]byte{0, 0, 0, 2}, idat[8:len(idat)-4]...))
	makeAPNG := func(seq, w uint32) []byte {
		return bytes.Join([][]byte{base[:33], actl, frame(0, 7), idat, frame(seq, w), fdat, base[len(base)-12:]}, nil)
	}
	picturePass(t, makeAPNG(1, 7), "png")
	pictureReject(t, makeAPNG(4, 7), "png")
	pictureReject(t, makeAPNG(1, 8), "png")
	pictureReject(t, makeAPNG(1, ^uint32(0)), "png")
}

func TestPictureGIF(t *testing.T) {
	palette := color.Palette{color.White, color.Black}
	a := image.NewPaletted(image.Rect(0, 0, 4, 3), palette)
	b := image.NewPaletted(a.Bounds(), palette)
	b.SetColorIndex(1, 1, 1)
	for _, frames := range [][]*image.Paletted{{a}, {a, b}} {
		var buf bytes.Buffer
		if e := gif.EncodeAll(&buf, &gif.GIF{Image: frames, Delay: make([]int, len(frames))}); e != nil {
			t.Fatal(e)
		}
		src := buf.Bytes()
		picturePass(t, src, "gif")
		pictureReject(t, src[:len(src)-1], "gif")
		binary.LittleEndian.PutUint16(src[6:], 1)
		pictureReject(t, src, "gif")
		binary.LittleEndian.PutUint16(src[6:], 10000)
		binary.LittleEndian.PutUint16(src[8:], 5000)
		picturePass(t, src, "gif")
		binary.LittleEndian.PutUint16(src[8:], 5001)
		pictureReject(t, src, "gif")
	}
}

func TestPictureJPEG(t *testing.T) {
	var buf bytes.Buffer
	im := image.NewGray(image.Rect(0, 0, 4, 2))
	im.SetGray(1, 1, color.Gray{180})
	if e := jpeg.Encode(&buf, im, nil); e != nil {
		t.Fatal(e)
	}
	base := buf.Bytes()
	meta := func(tag byte, text string) []byte {
		hdr := binary.BigEndian.AppendUint16([]byte{0xff, tag}, uint16(2+len(text)))
		return append(hdr, text...)
	}
	data := bytes.Join([][]byte{base[:2], meta(0xe1, "Exif\x00\x00fixture"), meta(0xe2, "ICC_PROFILE\x00fixture"),
		meta(0xed, "fixture"), meta(0xfe, "fixture"), base[2 : len(base)-2], meta(0xfe, "fixture"), base[len(base)-2:], []byte("fixture")}, nil)
	old := bytes.Clone(data)
	out, changed := PreparePicture(data, "jpg")
	if !changed || !bytes.Equal(out, base) || !bytes.Equal(old, data) {
		t.Fatal("JPEG scans changed or metadata retained")
	}
	pictureReject(t, data, "png")
	pictureReject(t, data[:len(data)-10], "jpg")
	data[4] = 0xff
	pictureReject(t, data, "jpg")
}

func TestPictureWebP(t *testing.T) {
	// Constant-color 3x2 test rasters generated locally with libwebp.
	unpack := func(s string) []byte {
		b, e := hex.DecodeString(s)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	lossless := unpack("524946461e000000574542505650384c110000002f0240001007508a2214a5c88188e87f0000")
	lossy := unpack("524946465200000057454250565038580a00000010000000020000010000414c50480700000000c8c8c8c8c8c80056503820240000007001009d012a03000200014026258c027401400000fefc378b565a88723e309a48ec0000")
	anim := unpack("524946468800000057454250565038580a00000012000000020000010000414e494d06000000000000000000414e4d462a000000000000000000020000010000780000025650384c110000002f0240001007508a2214a5c88188e87f0000414e4d462a000000000000000000020000010000780000005650384c110000002f024000000750bc9295b1ff8188e87f0000")
	picturePass(t, anim, "webp")
	for _, src := range [][]byte{lossless, lossy, anim} {
		for i := 0; i < len(src); i++ {
			pictureReject(t, src[:i], "webp")
		}
	}
	anim[52] = 1
	pictureReject(t, anim, "webp")
	for _, src := range [][]byte{lossless, lossy} {
		out, changed := PreparePicture(src, "webp")
		if !changed || !bytes.Equal(src, out) {
			t.Fatal("static payload changed")
		}
	}
	meta := func(tag string) []byte { return []byte(tag + "\x03\x00\x00\x00abc\x00") }
	tagged := bytes.Join([][]byte{lossy[:30], meta("ICCP"), lossy[30:], meta("XMP "), meta("EXIF"), meta("PRIV")}, nil)
	tagged[20] |= 0x2c
	binary.LittleEndian.PutUint32(tagged[4:], uint32(len(tagged)-8))
	out, changed := PreparePicture(tagged, "webp")
	if !changed || !bytes.Equal(out, lossy) || tagged[20] != 0x3c {
		t.Fatal("metadata, feature bits or RIFF size")
	}
	for _, idx := range []int{4, 16, 20, 24, 27, 34, 38, 50, 57, 60} {
		bad := bytes.Clone(lossy)
		bad[idx] = 0xff
		pictureReject(t, bad, "webp")
	}
	lossless[20] = 0
	pictureReject(t, lossless, "webp")
}

func TestPictureGuards(t *testing.T) {
	if !pictureSize(5000, 10000) || pictureSize(0, 1) || pictureSize(1, 0) || pictureSize(5001, 10000) || pictureSize(0xffffffff, 0xffffffff) {
		t.Fatal("canvas limits")
	}
	for _, ext := range []string{"gif", "png", "jpg", "webp", "other"} {
		pictureReject(t, nil, ext)
		pictureReject(t, []byte("unrecognized"), ext)
	}
	pictureReject(t, make([]byte, pictureLimit+1), "jpg")
}

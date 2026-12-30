package wxbridge

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image/jpeg"
	"image/png"
	"io"

	"golang.org/x/image/webp"
)

const pictureLimit = 10 << 20

func pictureSize(w, h uint32) bool {
	return w > 0 && h > 0 && uint64(w)*uint64(h) <= 50_000_000
}

// PreparePicture consumes a type-checked attachment snapshot. The bool marks
// the static-image processing branch, even when a clean bitstream needs no
// changes. An invalid picture returns nil, false. No output aliases the input.
func PreparePicture(data []byte, ext string) ([]byte, bool) {
	if len(data) == 0 || len(data) > pictureLimit {
		return nil, false
	}
	var out []byte
	switch ext {
	case "gif":
		if validPictureGIF(data) {
			return bytes.Clone(data), false
		}
	case "png":
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || !pictureSize(uint32(cfg.Width), uint32(cfg.Height)) {
			return nil, false
		}
		animated, ok := picturePNG(data, uint32(cfg.Width), uint32(cfg.Height))
		if !ok {
			return nil, false
		}
		if animated {
			return bytes.Clone(data), false
		}
		// The decoder and encoder both keep several uncompressed scanlines.
		if cfg.Width > 1<<20 {
			return nil, false
		}
		im, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, false
		}
		var buf pictureBuffer
		if png.Encode(&buf, im) == nil {
			out = buf.Bytes()
		}
	case "jpg":
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || !pictureSize(uint32(cfg.Width), uint32(cfg.Height)) {
			return nil, false
		}
		if _, err = jpeg.Decode(bytes.NewReader(data)); err == nil {
			out = pictureJPEG(data)
		}
	case "webp":
		out, changed := pictureWebP(data)
		if changed {
			// A plausible RIFF header alone does not establish that the
			// complete static image can be decoded. The bounded container
			// pass checks dimensions before allocation and strips metadata.
			if _, err := webp.Decode(bytes.NewReader(out)); err != nil {
				return nil, false
			}
		}
		return out, changed
	}
	return out, out != nil
}

type pictureBuffer struct{ bytes.Buffer }

func (b *pictureBuffer) Write(p []byte) (int, error) {
	if len(p) > pictureLimit-b.Len() {
		return 0, io.ErrShortWrite
	}
	return b.Buffer.Write(p)
}

// Walk the GIF block chain without allocating a decoded raster per frame.
func validPictureGIF(b []byte) bool {
	if len(b) < 13 || string(b[:6]) != "GIF87a" && string(b[:6]) != "GIF89a" {
		return false
	}
	word := func(b []byte) uint32 { return uint32(binary.LittleEndian.Uint16(b)) }
	table := func(flags byte) int {
		if flags&128 == 0 {
			return 0
		}
		return 6 << uint(flags&7)
	}
	w, h := word(b[6:]), word(b[8:])
	if !pictureSize(w, h) {
		return false
	}
	n := 13 + table(b[10])
	if n > len(b) {
		return false
	}
	b = b[n:]
	framed := false
	for len(b) > 0 {
		switch b[0] {
		case 0x3b:
			return framed && len(b) == 1
		case 0x21:
			if len(b) < 2 {
				return false
			}
			b = b[2:]
		case 0x2c:
			if len(b) < 10 {
				return false
			}
			x, y, fw, fh := word(b[1:]), word(b[3:]), word(b[5:]), word(b[7:])
			if fw == 0 || fh == 0 || x+fw > w || y+fh > h {
				return false
			}
			n := 10 + table(b[9])
			if len(b) < n+2 || b[n] < 2 || b[n] > 8 || b[n+1] == 0 {
				return false
			}
			b = b[n+1:]
			framed = true
		default:
			return false
		}
		for {
			if len(b) < 1 || int(b[0]) >= len(b) {
				return false
			}
			n := int(b[0])
			b = b[1+n:]
			if n == 0 {
				break
			}
		}
	}
	return false
}

// Validate chunk bounds, CRCs, sequencing and frame rectangles first. The
// standard PNG codec knows only the default image and would flatten APNG.
func picturePNG(data []byte, w, h uint32) (animated, valid bool) {
	b := data[8:] // signature and IHDR already checked by png.DecodeConfig
	word := binary.BigEndian.Uint32
	var count, frames, sequence uint32
	var base, hasData, separate bool
	for len(b) >= 12 {
		n := word(b)
		if n > uint32(len(b)-12) {
			return false, false
		}
		chunk := b[8 : 8+n]
		if crc32.ChecksumIEEE(b[4:8+n]) != word(b[8+n:]) {
			return false, false
		}
		switch string(b[4:8]) {
		case "acTL":
			if n != 8 || base || count != 0 || word(chunk) == 0 {
				return false, false
			}
			count = word(chunk)
		case "fcTL":
			if n != 26 || frames >= count || word(chunk) != sequence || frames > 0 && !hasData || chunk[24] > 2 || chunk[25] > 1 {
				return false, false
			}
			fw, fh, x, y := word(chunk[4:]), word(chunk[8:]), word(chunk[12:]), word(chunk[16:])
			if !pictureSize(fw, fh) || fw > w || fh > h || x > w-fw || y > h-fh || !base && (fw != w || fh != h) {
				return false, false
			}
			if frames == 0 {
				separate = base
			}
			sequence++
			frames++
			hasData = false
		case "IDAT":
			if frames > 1 || separate {
				return false, false
			}
			base = base || n != 0
			hasData = base
		case "fdAT":
			if n < 4 || !base || frames == 0 || frames == 1 && !separate || word(chunk) != sequence {
				return false, false
			}
			sequence++
			hasData = hasData || n > 4
		case "IEND":
			return count > 1 || separate, n == 0 && len(b) == 12 && base && frames == count && hasData
		}
		b = b[12+n:]
	}
	return false, false
}

// Keep quantization tables, all scans and byte stuffing verbatim. Drop
// application metadata and comments, including segments between scans.
// Only retain the fixed color hints for JFIF and Adobe, never thumbnails.
func pictureJPEG(data []byte) []byte {
	out := make([]byte, 2, len(data))
	copy(out, data[:2])
	b := data[2:]
	for len(b) >= 2 && b[0] == 0xff {
		if b[1] == 0xff {
			b = b[1:]
			continue
		}
		marker := b[1]
		if marker == 0xd9 {
			return append(out, b[:2]...)
		}
		if len(b) < 4 {
			return nil
		}
		n := int(binary.BigEndian.Uint16(b[2:])) + 2
		if n < 4 || n > len(b) {
			return nil
		}
		segment := b[:n]
		b = b[n:]
		switch {
		case marker == 0xe0 && n >= 18 && string(segment[4:9]) == "JFIF\x00":
			out = append(out, "\xff\xe0\x00\x10JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00"...)
		case marker == 0xee && n >= 16 && string(segment[4:9]) == "Adobe":
			out = append(out, "\xff\xee\x00\x0eAdobe\x00\x64\x00\x00\x00\x00"...)
			out = append(out, segment[15])
		case marker >= 0xe0 && marker <= 0xef || marker == 0xfe:
			continue
		default:
			out = append(out, segment...)
		}
		if marker != 0xda {
			continue
		}
		for start := 0; ; {
			i := bytes.IndexByte(b[start:], 0xff)
			if i < 0 {
				return nil
			}
			i += start
			j := i + 1
			for j < len(b) && b[j] == 0xff {
				j++
			}
			if j == len(b) {
				return nil
			}
			if b[j] == 0 || b[j] >= 0xd0 && b[j] <= 0xd7 {
				start = j + 1
				continue
			}
			out = append(out, b[:i]...)
			b = b[i:]
			break
		}
	}
	return nil
}

package wxbridge

import (
	"bytes"
	"encoding/binary"
)

func pictureLE24(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
}

// Each RIFF length excludes its padding byte. Reject truncated declarations
// before converting to int, including when compiled for a 32-bit target.
func nextPictureChunk(b []byte) (string, []byte, []byte) {
	if len(b) < 8 {
		return "", nil, nil
	}
	n := binary.LittleEndian.Uint32(b[4:])
	if n > uint32(len(b)-8) {
		return "", nil, nil
	}
	end := 8 + n + n%2
	if end > uint32(len(b)) {
		return "", nil, nil
	}
	return string(b[:4]), b[8 : 8+n], b[end:]
}

func pictureVP8(kind string, b []byte) (uint32, uint32, bool) {
	switch kind {
	case "VP8L":
		if len(b) < 7 || b[0] != 0x2f || b[4]&0xe0 != 0 {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(b[1:])
		w, h := 1+(bits&0x3fff), 1+((bits>>14)&0x3fff)
		return w, h, pictureSize(w, h)
	case "VP8 ":
		if len(b) < 11 || string(b[3:6]) != "\x9d\x01\x2a" {
			return 0, 0, false
		}
		tag := pictureLE24(b)
		// Visible key frame, version 0..3, and a bounded first partition.
		if tag&0x19 != 0x10 || tag>>5 == 0 || tag>>5 >= uint32(len(b)-10) {
			return 0, 0, false
		}
		w, h := uint32(binary.LittleEndian.Uint16(b[6:])&0x3fff), uint32(binary.LittleEndian.Uint16(b[8:])&0x3fff)
		return w, h, pictureSize(w, h)
	}
	return 0, 0, false
}

func pictureAlpha(b []byte, w, h uint32) bool {
	if len(b) < 2 || b[0]&0xe2 != 0 {
		return false
	}
	return b[0]&1 != 0 || uint64(len(b)-1) == uint64(w)*uint64(h)
}

func pictureWebPFrame(b []byte, w, h uint32) bool {
	if len(b) < 16 || b[15]&0xfc != 0 {
		return false
	}
	x, y := 2*pictureLE24(b), 2*pictureLE24(b[3:])
	fw, fh := 1+pictureLE24(b[6:]), 1+pictureLE24(b[9:])
	if x+fw > w || y+fh > h {
		return false
	}
	kind, data, rest := nextPictureChunk(b[16:])
	if kind == "ALPH" {
		if !pictureAlpha(data, fw, fh) {
			return false
		}
		kind, data, rest = nextPictureChunk(rest)
		if kind != "VP8 " {
			return false
		}
	}
	a, c, ok := pictureVP8(kind, data)
	return ok && len(rest) == 0 && a == fw && c == fh
}

// Check container and frame dimensions, without decompressing WebP entropy
// streams. Preserve animation bytes. Static outputs keep only pixel chunks
// and the extended canvas, with ICC/EXIF/XMP feature bits cleared.
func pictureWebP(data []byte) ([]byte, bool) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" ||
		binary.LittleEndian.Uint32(data[4:]) != uint32(len(data)-8) {
		return nil, false
	}
	out := make([]byte, 12, len(data))
	copy(out, data[:12])
	var w, h uint32
	var extended, motion, animHeader, frame, pixels, alpha bool
	for b := data[12:]; len(b) > 0; {
		before := b
		kind, chunk, rest := nextPictureChunk(b)
		b = rest
		if kind == "" || alpha && !pixels && kind != "VP8 " {
			return nil, false
		}
		switch kind {
		case "VP8X":
			if len(before) != len(data)-12 || len(chunk) != 10 || chunk[0]&0xc1 != 0 || pictureLE24(chunk[1:]) != 0 {
				return nil, false
			}
			w, h = 1+pictureLE24(chunk[4:]), 1+pictureLE24(chunk[7:])
			if !pictureSize(w, h) {
				return nil, false
			}
			extended, motion = true, chunk[0]&2 != 0
		case "ANIM":
			if !motion || animHeader || len(chunk) != 6 {
				return nil, false
			}
			animHeader = true
		case "ANMF":
			if !animHeader || !pictureWebPFrame(chunk, w, h) {
				return nil, false
			}
			frame = true
		case "ALPH":
			if !extended || motion || pixels || alpha || data[20]&0x10 == 0 || !pictureAlpha(chunk, w, h) {
				return nil, false
			}
			alpha = true
		case "VP8L", "VP8 ":
			a, c, ok := pictureVP8(kind, chunk)
			if motion || pixels || !ok || extended && (a != w || c != h) {
				return nil, false
			}
			pixels = true
		default:
			// No private chunks are required to display a static raster.
			continue
		}
		if !motion {
			out = append(out, before[:8+len(chunk)]...)
			if len(chunk)%2 != 0 {
				out = append(out, 0)
			}
			if kind == "VP8X" {
				out[20] &= 0x10
			}
		}
	}
	if motion && frame {
		return bytes.Clone(data), false
	}
	if !pixels {
		return nil, false
	}
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out, true
}

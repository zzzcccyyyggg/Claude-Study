package vmagent

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"path"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
	"strconv"
	"strings"
	"wscompute/station"
)

func matchesImageFormat(name, kind string) bool {
	ext := strings.ToLower(path.Ext(name))
	switch kind {
	case "png", "bmp", "webp":
		return ext == "."+kind
	case "jpeg":
		return ext == ".jpg" || ext == ".jpeg"
	}
	return false
}

// Read just the IFD0 orientation. The encoders omit the source metadata.
func exifOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 255 || b[1] != 216 {
		return 1
	}
	for b = b[2:]; len(b) >= 4 && b[0] == 255; {
		tag := b[1]
		if tag == 255 {
			b = b[1:]
			continue
		}
		if tag == 218 || tag == 217 {
			return 1
		}
		size := int(binary.BigEndian.Uint16(b[2:]))
		if size < 2 || size+2 > len(b) {
			return 1
		}
		data := b[4 : size+2]
		b = b[size+2:]
		if tag != 225 || !bytes.HasPrefix(data, []byte("Exif\x00\x00")) || len(data) < 14 {
			continue
		}
		t := data[6:]
		var order binary.ByteOrder
		switch string(t[:2]) {
		case "II":
			order = binary.LittleEndian
		case "MM":
			order = binary.BigEndian
		default:
			continue
		}
		if order.Uint16(t[2:]) != 42 {
			continue
		}
		off := uint64(order.Uint32(t[4:]))
		if off+2 > uint64(len(t)) {
			continue
		}
		n := order.Uint16(t[off:])
		d := t[off+2:]
		for i := uint16(0); i < n && len(d) >= 12; i++ {
			if order.Uint16(d) == 274 && order.Uint16(d[2:]) == 3 && order.Uint32(d[4:]) == 1 {
				v := order.Uint16(d[8:])
				if v >= 1 && v <= 8 {
					return int(v)
				}
			}
			d = d[12:]
		}
	}
	return 1
}
func photo(src image.Image, orientation, x, y int) color.Color {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	switch orientation {
	case 2:
		x = w - 1 - x
	case 3:
		x, y = w-1-x, h-1-y
	case 4:
		y = h - 1 - y
	case 5:
		x, y = y, x
	case 6:
		x, y = y, h-1-x
	case 7:
		x, y = w-1-y, h-1-x
	case 8:
		x, y = w-1-y, x
	}
	return src.At(x+src.Bounds().Min.X, y+src.Bounds().Min.Y)
}

// Bilinear interpolation uses premultiplied channels to preserve transparency.
func sample(src image.Image, orientation, w, h int, x, y float64) color.RGBA {
	x0, y0 := int(x), int(y)
	x1, y1 := min(w-1, x0+1), min(h-1, y0+1)
	dx, dy := x-float64(x0), y-float64(y0)
	a, b, c, d := photo(src, orientation, x0, y0), photo(src, orientation, x1, y0), photo(src, orientation, x0, y1), photo(src, orientation, x1, y1)
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	cr, cg, cb, ca := c.RGBA()
	dr, dg, db, da := d.RGBA()
	blend := func(a, b, c, d uint32) uint8 {
		return uint8(math.Round(((float64(a)*(1-dx)+float64(b)*dx)*(1-dy) + (float64(c)*(1-dx)+float64(d)*dx)*dy) / 257))
	}
	return color.RGBA{blend(ar, br, cr, dr), blend(ag, bg, cg, dg), blend(ab, bb, cb, db), blend(aa, ba, ca, da)}
}
func (f *FolderService) imageTask(ctx context.Context, id string, q station.TaskRequest) (result station.TaskResult, err error) {
	in, st, e := f.input(q.Args[0], 64<<20)
	if e != nil {
		return result, e
	}
	b, e := readContextLimited(ctx, in, 64<<20)
	if check := checkedClose(in, st); check != nil {
		return result, check
	}
	if check := ctx.Err(); check != nil {
		return result, check
	}
	if e != nil || int64(len(b)) != st.Size() {
		return result, errImage
	}
	cfg, format, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || !matchesImageFormat(q.Args[0], format) || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16777216/cfg.Height {
		return result, errImage
	}
	// The client defaults to PNG for all non-JPEG inputs. An explicit
	// conversion below may override this, including conversion to JPEG.
	if format != "jpeg" {
		format = "png"
	}
	orientation := exifOrientation(b)
	iw, ih := cfg.Width, cfg.Height
	if orientation >= 5 {
		iw, ih = ih, iw
	}
	ox, oy, w, h := 0, 0, iw, ih
	args := q.Args[1:]
	switch q.Task {
	case "图片转格式":
		format = strings.ToLower(args[0])
	case "图片改尺寸":
		limit, _ := strconv.Atoi(args[0])
		if side := max(w, h); side > limit {
			w, h = max(1, (w*limit+side/2)/side), max(1, (h*limit+side/2)/side)
		}
	case "图片裁剪":
		ox, _ = strconv.Atoi(args[0])
		oy, _ = strconv.Atoi(args[1])
		w, _ = strconv.Atoi(args[2])
		h, _ = strconv.Atoi(args[3])
		if ox+w > iw || oy+h > ih {
			return result, fileFailure("bounds", "裁剪范围超过图像边界")
		}
	}
	if format == "jpeg" {
		format = "jpg"
	}
	src, decoded, e := image.Decode(bytes.NewReader(b))
	if e != nil || !matchesImageFormat(q.Args[0], decoded) || src.Bounds().Dx() != cfg.Width || src.Bounds().Dy() != cfg.Height {
		return result, errImage
	}
	if decoded == "webp" {
		src = webpImage(src)
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	resize := q.Task == "图片改尺寸" && (w != iw || h != ih)
	for y := 0; y < h; y++ {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		for x := 0; x < w; x++ {
			if resize {
				fx, fy := (float64(x)+.5)*float64(iw)/float64(w)-.5, (float64(y)+.5)*float64(ih)/float64(h)-.5
				dst.Set(x, y, sample(src, orientation, iw, ih, fx, fy))
			} else {
				dst.Set(x, y, photo(src, orientation, x+ox, y+oy))
			}
		}
	}
	return f.stageResult(ctx, "成果/image-"+id+"."+format, archiveLimit, func(w io.Writer) error {
		if format == "png" {
			return png.Encode(w, dst)
		}
		flat := image.NewRGBA(dst.Bounds())
		draw.Draw(flat, flat.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(flat, flat.Bounds(), dst, image.Point{}, draw.Over)
		return jpeg.Encode(w, flat, &jpeg.Options{Quality: 90})
	})
}

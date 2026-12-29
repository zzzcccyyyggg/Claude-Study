package vmagent

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"wscompute/station"
)

// srLayers in the Windows station reads a single pinned ONNX file at fixed
// offsets. No graph, opcodes or filenames from an ONNX file are interpreted.
type espcnLayer struct {
	in, out, kernel int
	bias, weights   []float32
}

func espcnLayers(raw []byte) ([]espcnLayer, error) {
	p, ok := station.LookupTool("onnx-espcn-3x-395472c")
	if !ok || !p.Verify(bytes.NewReader(raw), false) {
		return nil, errToolChanged
	}
	spec := [][5]int{
		{1, 64, 5, 0x387, 0x4a5},
		{64, 64, 3, 0x1dbb, 0x1edb},
		{64, 32, 3, 0x25ef1, 0x25f91},
		{32, 9, 3, 0x37fa5, 0x37fe7},
	}
	values := func(offset, n int) []float32 {
		v := make([]float32, n)
		for i := range v {
			v[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[offset+4*i:]))
		}
		return v
	}
	layers := make([]espcnLayer, len(spec))
	for i, s := range spec {
		n := s[0] * s[1] * s[2] * s[2]
		if s[3]+4*s[1] > len(raw) || s[4]+4*n > len(raw) {
			return nil, errToolChanged
		}
		layers[i] = espcnLayer{s[0], s[1], s[2], values(s[3], s[1]), values(s[4], n)}
	}
	return layers, nil
}

// Planar [channel][row][column]. Process only the overlapping portion of
// each shifted row, equivalent to zero padding. Round each product to f32.
func (l espcnLayer) apply(ctx context.Context, src []float32, w, h int, relu bool) ([]float32, error) {
	n, k := w*h, l.kernel
	dst := make([]float32, n*l.out)
	for o := 0; o < l.out; o++ {
		plane := dst[o*n : (o+1)*n]
		for i := range plane {
			plane[i] = l.bias[o]
		}
		for c := 0; c < l.in; c++ {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			input := src[c*n : (c+1)*n]
			for ky := 0; ky < k; ky++ {
				dy := ky - k/2
				for kx := 0; kx < k; kx++ {
					dx := kx - k/2
					a := l.weights[((o*l.in+c)*k+ky)*k+kx]
					x0, x1 := max(0, -dx), min(w, w-dx)
					if x1 <= x0 {
						continue
					}
					for y := max(0, -dy); y < min(h, h-dy); y++ {
						row := plane[y*w+x0 : y*w+x1]
						pixels := input[(y+dy)*w+x0+dx : (y+dy)*w+x1+dx]
						for i, v := range pixels {
							row[i] += float32(v * a)
						}
					}
				}
			}
		}
		if relu {
			for i, v := range plane {
				plane[i] = max(0, v)
			}
		}
	}
	return dst, nil
}

func srColor(p []byte, w, h, x, y, dx, dy int) byte {
	nx := max(0, min(w-1, x+dx-1))
	ny := max(0, min(h-1, y+dy-1))
	wx, wy := 2, 2
	if dx == 1 {
		wx = 3
	}
	if dy == 1 {
		wy = 3
	}
	a := wx*int(p[y*w+x]) + (3-wx)*int(p[y*w+nx])
	b := wx*int(p[ny*w+x]) + (3-wx)*int(p[ny*w+nx])
	return byte((a*wy + b*(3-wy) + 4) / 9)
}

// The four convolution radii sum to five. Pad every 128x128 tile with five
// source pixels and discard the overlap when interleaving the nine outputs.
func upscaleESPCN(ctx context.Context, src image.Image, orientation int, layers []espcnLayer) (*image.NRGBA, error) {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if orientation >= 5 {
		w, h = h, w
	}
	if w < 1 || h < 1 || w > 262144/h {
		return nil, errModelScale
	}
	n := w * h
	luma, cb, cr, alpha := make([]float32, n), make([]byte, n), make([]byte, n), make([]byte, n)
	for y := 0; y < h; y++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(photo(src, orientation, x, y)).(color.NRGBA)
			i := y*w + x
			y8, u, v := color.RGBToYCbCr(c.R, c.G, c.B)
			luma[i], cb[i], cr[i], alpha[i] = float32(y8)/255, u, v, c.A
		}
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w*3, h*3))
	for top := 0; top < h; top += 128 {
		for left := 0; left < w; left += 128 {
			x0, y0 := max(0, left-5), max(0, top-5)
			tw, th := min(w, left+133)-x0, min(h, top+133)-y0
			tile := make([]float32, tw*th)
			for y := 0; y < th; y++ {
				start := (y0+y)*w + x0
				copy(tile[y*tw:], luma[start:start+tw])
			}
			for i, l := range layers {
				var e error
				tile, e = l.apply(ctx, tile, tw, th, i < len(layers)-1)
				if e != nil {
					return nil, e
				}
			}
			for y := top; y < min(top+128, h); y++ {
				for x := left; x < min(left+128, w); x++ {
					for dy := 0; dy < 3; dy++ {
						for dx := 0; dx < 3; dx++ {
							i := (dy*3+dx)*tw*th + (y-y0)*tw + x - x0
							y8 := byte(min(255, max(0, float32(tile[i]*255)+0.5)))
							u := srColor(cb, w, h, x, y, dx, dy)
							v := srColor(cr, w, h, x, y, dx, dy)
							r, g, b := color.YCbCrToRGB(y8, u, v)
							a := srColor(alpha, w, h, x, y, dx, dy)
							dst.SetNRGBA(3*x+dx, 3*y+dy, color.NRGBA{R: r, G: g, B: b, A: a})
						}
					}
				}
			}
		}
	}
	return dst, nil
}

func (w *taskDir) upscale(ctx context.Context, id string, src image.Image, orientation int) (out station.TaskResult, err error) {
	raw, e := w.readModel("图片放大", "super-resolution-10.onnx")
	if e != nil {
		return out, e
	}
	layers, e := espcnLayers(raw)
	if e != nil {
		return out, e
	}
	dst, e := upscaleESPCN(ctx, src, orientation, layers)
	if e != nil {
		return out, e
	}
	return w.files.stageResult(ctx, "成果/upscale-"+id+".png", 32<<20, func(dstFile io.Writer) error { return png.Encode(dstFile, dst) })
}

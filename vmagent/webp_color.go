package vmagent

import (
	"image"
	"image/color"
)

// Lossy WebP stores 4:2:0 chroma with studio-range luma (RFC 9649,
// section 2.5). image.YCbCr.At applies full-range JPEG conversion.
// Keep VP8L pixels unchanged and read a separate alpha plane if present.
func webpImage(src image.Image) image.Image {
	switch v := src.(type) {
	case *image.YCbCr:
		return webpPlanes{YCbCr: v}
	case *image.NYCbCrA:
		return webpPlanes{YCbCr: &v.YCbCr, alpha: v}
	}
	return src
}

type webpPlanes struct {
	*image.YCbCr
	alpha *image.NYCbCrA
}

func (webpPlanes) ColorModel() color.Model { return color.NRGBAModel }

func (p webpPlanes) At(x, y int) color.Color {
	if !image.Pt(x, y).In(p.Rect) {
		return color.NRGBA{}
	}
	a := uint8(255)
	if p.alpha != nil {
		a = p.alpha.A[p.alpha.AOffset(x, y)]
	}
	// Center each chroma sample between its four luma neighbors and
	// interpolate with 3:1 weights. Replicate the outermost sample at edges.
	xx := max(p.Rect.Min.X, min(p.Rect.Max.X-1, x+2*(x&1)-1))
	yy := max(p.Rect.Min.Y, min(p.Rect.Max.Y-1, y+2*(y&1)-1))
	i, j, k, l := p.COffset(x, y), p.COffset(xx, y), p.COffset(x, yy), p.COffset(xx, yy)
	chroma := func(c []uint8) int { return ((9*int(c[i]) + 3*int(c[j]) + 3*int(c[k]) + int(c[l]) + 8) >> 4) - 128 }
	u, v := chroma(p.Cb), chroma(p.Cr)
	lum := (int(p.Y[p.YOffset(x, y)]) - 16) * 298
	clamp := func(n int) uint8 { return uint8(min(255, max(0, (lum+n+128)>>8))) }
	return color.NRGBA{R: clamp(409 * v), G: clamp(-100*u - 208*v), B: clamp(516 * u), A: a}
}

package wxbridge

import (
	"image"
	"image/color"
	"math"
)

type shade struct{ r, g, b uint8 }

func (s shade) green() bool {
	return int(s.g) > int(s.r)+40 && int(s.g) > int(s.b)+25
}

func (s shade) differs(t shade, limit int) bool {
	return distance(int(s.r), int(t.r)) > limit || distance(int(s.g), int(t.g)) > limit || distance(int(s.b), int(t.b)) > limit
}

// modeShade resolves equal counts by ascending packed RGB.
func modeShade(pixels []shade) shade {
	counts := make(map[shade]int)
	var chosen shade
	best := 0
	key := func(s shade) uint32 { return uint32(s.r)<<16 | uint32(s.g)<<8 | uint32(s.b) }
	for _, p := range pixels {
		counts[p]++
		if n := counts[p]; n > best || n == best && key(p) < key(chosen) {
			chosen, best = p, n
		}
	}
	return chosen
}

type panel struct {
	area          image.Rectangle
	width, height int
	pixels        []shade
	bg            shade
}

func samplePanel(img image.Image, area image.Rectangle) *panel {
	w, h := area.Dx(), area.Dy()
	p := &panel{area: area, width: w, height: h, pixels: make([]shade, w*h)}
	edge := make([]shade, 0, 4*h)
	for y := 0; y < h; y++ {
		row := p.pixels[y*w : (y+1)*w]
		for x := range row {
			px, py := x+area.Min.X, y+area.Min.Y
			switch src := img.(type) {
			case *image.NRGBA:
				v := src.NRGBAAt(px, py)
				row[x] = shade{v.R, v.G, v.B}
			case *image.RGBA:
				v := src.RGBAAt(px, py)
				if v.A == 255 {
					row[x] = shade{v.R, v.G, v.B}
					continue
				}
				q := color.NRGBAModel.Convert(v).(color.NRGBA)
				row[x] = shade{q.R, q.G, q.B}
			default:
				v := color.NRGBAModel.Convert(img.At(px, py)).(color.NRGBA)
				row[x] = shade{v.R, v.G, v.B}
			}
		}
		edge = append(edge, row[:min(4, w)]...)
	}
	p.bg = modeShade(edge)
	return p
}

// The original samples at most 64x16 pixels after RGB bicubic reduction.
// Use a separable cubic with a widened footprint on downsampling and round
// each 8-bit pass, including near the cropped edge.
type taps struct {
	start   int
	weights []int
}

func cubic(x float64) float64 {
	x = math.Abs(x)
	switch {
	case x < 1:
		return ((1.5*x-2.5)*x)*x + 1
	case x < 2:
		return ((-0.5*x+2.5)*x-4)*x + 2
	default:
		return 0
	}
}

const coeffBits = 22

func filters(size, target int) []taps {
	out := make([]taps, target)
	scale := float64(size) / float64(target)
	for i := range out {
		mid := (float64(i) + .5) * scale
		start, end := max(0, int(mid-2*scale+.5)), min(size, int(mid+2*scale+.5))
		t := taps{start: start, weights: make([]int, end-start)}
		value := func(j int) float64 { return cubic((float64(start+j) + .5 - mid) / scale) }
		sum := 0.0
		for j := range t.weights {
			sum += value(j)
		}
		for j := range t.weights {
			t.weights[j] = int(math.Round(value(j) / sum * (1 << coeffBits)))
		}
		out[i] = t
	}
	return out
}

func convolve(pixels []shade, step int, k taps) shade {
	const half = 1 << (coeffBits - 1)
	r, g, b := half, half, half
	for i, w := range k.weights {
		v := pixels[(k.start+i)*step]
		r += int(v.r) * w
		g += int(v.g) * w
		b += int(v.b) * w
	}
	clip := func(x int) uint8 { return uint8(max(0, min(255, x>>coeffBits))) }
	return shade{clip(r), clip(g), clip(b)}
}

func (p *panel) green(area image.Rectangle) bool {
	r := area.Sub(p.area.Min)
	w, h := min(r.Dx(), 64), min(r.Dy(), 16)
	step := p.width
	pixels := p.pixels[r.Min.Y*step+r.Min.X:]
	if w < r.Dx() {
		reduced := make([]shade, w*r.Dy())
		kernel := filters(r.Dx(), w)
		for y := 0; y < r.Dy(); y++ {
			for x, k := range kernel {
				reduced[y*w+x] = convolve(pixels[y*step:], 1, k)
			}
		}
		step, pixels = w, reduced
	}
	var down []taps
	if h < r.Dy() {
		down = filters(r.Dy(), h)
	}
	count := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := pixels[y*step+x]
			if down != nil {
				v = convolve(pixels[x:], step, down[y])
			}
			if v.green() {
				count++
			}
		}
	}
	return count*20 >= 3*w*h
}

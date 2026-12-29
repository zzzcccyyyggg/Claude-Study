package wxbridge

import (
	"errors"
	"fmt"
	"image"
	"slices"
)

type span struct{ start, end int }

func spans(flags []bool, gap int) []span {
	var found []span
	for i, on := range flags {
		if !on {
			continue
		}
		if len(found) == 0 || i-found[len(found)-1].end >= gap {
			found = append(found, span{i, i + 1})
		} else {
			found[len(found)-1].end = i + 1
		}
	}
	return found
}

type pixelBlock struct {
	box    image.Rectangle
	side   string
	avatar bool
}

// The mask lives in panel-local coordinates. Remove near-solid columns
// first, then rows. An avatar supplies the side for its entire band.
func (p *panel) blocks() ([]pixelBlock, error) {
	w, h := p.width, p.height
	if w < 40 || h < 8 {
		return nil, nil
	}
	mask := make([]bool, w*h)
	colCounts := make([]int, w)
	for i, v := range p.pixels {
		if v.differs(p.bg, 6) {
			mask[i] = true
			colCounts[i%w]++
		}
	}
	rows := make([]bool, h)
	for y := range h {
		row := mask[y*w : (y+1)*w]
		n := 0
		for x, active := range row {
			if active && colCounts[x]*10 > 9*h {
				row[x] = false
			} else if active {
				n++
			}
		}
		if n*10 > 9*w {
			clear(row)
		} else {
			rows[y] = n > 0
		}
	}
	var out []pixelBlock
	cols := make([]bool, w)
	for _, band := range spans(rows, 4) {
		clear(cols)
		for y := band.start; y < band.end; y++ {
			for x, v := range mask[y*w : (y+1)*w] {
				if v {
					cols[x] = true
				}
			}
		}
		start, side := len(out), ""
		for _, run := range spans(cols, 5) {
			if len(out) >= 4096 {
				return nil, errors.New("excessively fragmented message panel")
			}
			top, bottom := band.end, band.start
			for y := band.start; y < band.end; y++ {
				if slices.Contains(mask[y*w+run.start:y*w+run.end], true) {
					top = min(top, y)
					bottom = y + 1
				}
			}
			box := image.Rect(run.start, top, run.end, bottom)
			mark := ""
			if max(box.Dx(), box.Dy()) <= 64 && distance(box.Dx(), box.Dy()) <= 8 {
				switch {
				case box.Min.X*25 <= 3*w:
					mark = "L"
				case box.Max.X*25 >= 22*w:
					mark = "R"
				}
			}
			if mark != "" {
				side = mark
			}
			out = append(out, pixelBlock{box: box.Add(p.area.Min), avatar: mark != ""})
		}
		for i := start; i < len(out); i++ {
			out[i].side = side
		}
	}
	return out, nil
}

// ring measures a three-pixel border two pixels in, omitting the corners.
func (p *panel) ring(box image.Rectangle) (float64, bool) {
	r := box.Sub(p.area.Min)
	if r.Dx() < 22 || r.Dy() < 22 {
		return 0, false
	}
	edge := make([]shade, 0, 6*(r.Dx()+r.Dy()-40))
	for pad := 2; pad < 5; pad++ {
		for _, y := range []int{r.Min.Y + pad, r.Max.Y - pad - 1} {
			edge = append(edge, p.pixels[y*p.width+r.Min.X+10:y*p.width+r.Max.X-10]...)
		}
		for y := r.Min.Y + 10; y < r.Max.Y-10; y++ {
			edge = append(edge, p.pixels[y*p.width+r.Min.X+pad], p.pixels[y*p.width+r.Max.X-pad-1])
		}
	}
	mode := modeShade(edge)
	n := 0
	for _, v := range edge {
		if !v.differs(mode, 8) {
			n++
		}
	}
	return threePlaces(float64(n) / float64(len(edge))), true
}

// A difference hash compares nine equally spaced sample columns on eight
// rows. RGB sums give the same ordering as the per-pixel arithmetic means.
func (p *panel) differenceHash(box image.Rectangle) string {
	r := box.Sub(p.area.Min)
	var bits uint64
	for y := range 8 {
		row := (r.Min.Y+y*r.Dy()/8)*p.width + r.Min.X
		prev := 0
		for x := range 9 {
			v := p.pixels[row+x*r.Dx()/9]
			sum := int(v.r) + int(v.g) + int(v.b)
			if x != 0 {
				bits <<= 1
				if sum > prev {
					bits++
				}
			}
			prev = sum
		}
	}
	return fmt.Sprintf("%016x", bits)
}

func corners(r image.Rectangle) *[4]int { return &[4]int{r.Min.X, r.Min.Y, r.Max.X, r.Max.Y} }

func (p *panel) pairBlocks(found []Bubble, blocks []pixelBlock) []Bubble {
	if len(blocks) == 0 {
		return found
	}
	used := make([]bool, len(found))
	out := make([]Bubble, 0, len(found))
	for _, blk := range blocks {
		if blk.avatar {
			continue
		}
		box := blk.box
		first := -1
		for i, b := range found {
			if used[i] {
				continue
			}
			cx, cy := b.X0+(b.X1-b.X0)/2, b.Y0+(b.Y1-b.Y0)/2
			if cx < box.Min.X-3 || cx > box.Max.X+3 || cy < box.Min.Y-3 || cy > box.Max.Y+3 {
				continue
			}
			used[i] = true
			if first < 0 {
				first = len(out)
				b.Block = corners(box)
				out = append(out, b)
				continue
			}
			joined := &out[first]
			joined.Lines = append(joined.Lines, b.Lines...)
			joined.X0 = min(joined.X0, b.X0)
			joined.X1 = max(joined.X1, b.X1)
			joined.Y1 = max(joined.Y1, b.Y1)
		}
		if first >= 0 {
			item := &out[first]
			item.Text = joinText(item.Lines)
			if ring, ok := p.ring(box); ok && ring < .8 {
				item.Media = true
				if blk.side != "" {
					item.Side = blk.side
				}
			}
		} else if blk.side != "" && box.Dx() >= 36 && box.Dy() >= 36 {
			out = append(out, Bubble{
				Side: blk.side, Media: true, Lines: []OCRLine{}, Text: "[图] " + p.differenceHash(box),
				X0: box.Min.X, Y0: box.Min.Y, X1: box.Max.X, Y1: box.Max.Y,
				Anchor: [2]int{box.Min.X + box.Dx()/2, box.Min.Y + box.Dy()/2}, Block: corners(box),
			})
		}
	}
	for i, b := range found {
		if !used[i] {
			out = append(out, b)
		}
	}
	slices.SortStableFunc(out, func(a, b Bubble) int {
		if a.Y0 != b.Y0 {
			return a.Y0 - b.Y0
		}
		return a.X0 - b.X0
	})
	return out
}

// In group conversations the avatar can connect the name and the body
// into one block. Re-evaluate only the visible content below the name.
func (p *panel) relabel(b *Bubble) {
	if b.Block == nil || b.Label == nil {
		return
	}
	v := b.Block
	top := max(v[1], b.Label[3]+1)
	if v[2]-v[0] < 2 || v[3]-top < 2 {
		return
	}
	first, last := v[3], top
	for y := top; y < v[3]; y++ {
		base := (y-p.area.Min.Y)*p.width - p.area.Min.X
		for _, pixel := range p.pixels[base+v[0] : base+v[2]] {
			if pixel.differs(p.bg, 6) {
				first = min(first, y)
				last = y + 1
				break
			}
		}
	}
	if last <= first {
		return
	}
	box := image.Rect(v[0], first, v[2], last)
	b.Block = corners(box)
	if rate, ok := p.ring(box); ok {
		b.Media = rate < .8
	}
}

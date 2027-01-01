package wxbridge

import (
	"image"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Bubble is a candidate in reading order. Block and Label are optional
// [left,top,right,bottom] rectangles in the same coordinates as the OCR.
type Bubble struct {
	Side   string    `json:"side"`
	Text   string    `json:"text"`
	Sender string    `json:"sender,omitempty"`
	Media  bool      `json:"media,omitempty"`
	X0     int       `json:"x0"`
	Y0     int       `json:"y0"`
	X1     int       `json:"x1"`
	Y1     int       `json:"y1"`
	Anchor [2]int    `json:"anchor"`
	Lines  []OCRLine `json:"lines"`
	Block  *[4]int   `json:"block,omitempty"`
	Label  *[4]int   `json:"label,omitempty"`
}

// Event never promotes OCR text into independent copy or notification evidence.
func (b Bubble) Event(title string) Event {
	return Event{Title: title, Side: b.Side, Sender: b.Sender, OCR: b.Text, Media: b.Media,
		pixelOnly: b.Media && b.Lines != nil && len(b.Lines) == 0}
}

// ReadBubbles uses a pre-cropped message panel. Its Bounds and the supplied
// OCR lines must use the same coordinate system, even on a translated image.
func ReadBubbles(img image.Image, lines []OCRLine, group bool) ([]Bubble, error) {
	if img == nil || !validBounds(img.Bounds()) {
		return nil, errChatLayout
	}
	return readBubbles(img, img.Bounds(), lines, group)
}

func readBubbles(img image.Image, area image.Rectangle, lines []OCRLine, group bool) ([]Bubble, error) {
	sorted, err := prepareOCR(area, lines)
	if err != nil {
		return nil, err
	}
	grid := samplePanel(img, area)
	found := segmentRows(area, sorted, grid)
	blocks, err := grid.blocks()
	if err != nil {
		return nil, err
	}
	found = grid.pairBlocks(found, blocks)
	if group {
		for i := range found {
			splitSender(&found[i])
			grid.relabel(&found[i])
		}
	}
	return found, nil
}

// TextBubbles is the geometry-only fallback. Pixel-based side detection and
// media inference are unavailable without a panel.
func TextBubbles(area image.Rectangle, lines []OCRLine, group bool) ([]Bubble, error) {
	if !validBounds(area) {
		return nil, errChatLayout
	}
	sorted, err := prepareOCR(area, lines)
	if err != nil {
		return nil, err
	}
	found := segmentRows(area, sorted, nil)
	if group {
		for i := range found {
			splitSender(&found[i])
		}
	}
	return found, nil
}

func distance(a, b int) int { return max(a-b, b-a) }

var timeMarker = regexp.MustCompile(`^(?:\p{Nd}{1,2}:\p{Nd}{2}(?::\p{Nd}{2})?|(?:上午|下午|晚上|凌晨|中午)\p{Nd}{1,2}:\p{Nd}{2}|(?:昨天|前天|星期|周[一二三四五六日天]|yesterday|mon|tue|wed|thu|fri|sat|sun).*|(?:\p{Nd}{4}[/年-])?\p{Nd}{1,2}[/月-]\p{Nd}{1,2}.*)$`)

func isTimeMarker(box image.Rectangle, line OCRLine) bool {
	return distance(line.X0+line.X1, box.Min.X+box.Max.X)*25 < 6*box.Dx() && timeMarker.MatchString(fold(line.Text))
}

func joinLine(a *OCRLine, b OCRLine) bool {
	h := min(a.Y1-a.Y0, b.Y1-b.Y0)
	overlap := min(a.Y1, b.Y1) - max(a.Y0, b.Y0)
	left, right := *a, b
	if b.X0 < a.X0 {
		left, right = b, *a
	}
	gap := right.X0 - left.X1
	if 2*overlap < h || gap > max(60, 3*h) {
		return false
	}
	na := max(1, utf8.RuneCountInString(strings.TrimSpace(a.Text)))
	nb := max(1, utf8.RuneCountInString(strings.TrimSpace(b.Text)))
	space := ""
	if 5*gap > 2*h {
		space = " "
	}
	*a = OCRLine{
		X0: left.X0, Y0: min(a.Y0, b.Y0), X1: max(a.X1, b.X1), Y1: max(a.Y1, b.Y1),
		Text:  left.Text + space + right.Text,
		Score: threePlaces((a.Score*float64(na) + b.Score*float64(nb)) / float64(na+nb)),
	}
	return true
}

func lineAnchor(first OCRLine) [2]int {
	return [2]int{first.X0 + min(40, (first.X1-first.X0)/2), first.Y0 + (first.Y1-first.Y0)/2}
}

func segmentRows(area image.Rectangle, lines []OCRLine, grid *panel) []Bubble {
	// The input is a private sorted copy. Merging precedes score filtering:
	// a weak fragment can form part of a strong line.
	merged := lines[:0]
	for _, l := range lines {
		if len(merged) == 0 || !joinLine(&merged[len(merged)-1], l) {
			merged = append(merged, l)
		}
	}
	keep := merged[:0]
	heights := make([]int, 0, len(merged))
	for _, l := range merged {
		if l.Score < 0.5 || strings.TrimSpace(l.Text) == "" || isTimeMarker(area, l) {
			continue
		}
		keep = append(keep, l)
		heights = append(heights, l.Y1-l.Y0)
	}
	out := make([]Bubble, 0, len(keep))
	if len(keep) == 0 {
		return out
	}
	slices.Sort(heights)
	h := heights[len(heights)/2]
	for _, l := range keep {
		side := "L"
		if grid != nil && l.X1-l.X0 >= 2 && l.Y1-l.Y0 >= 2 {
			if grid.green(l.rect()) {
				side = "R"
			}
		} else if l.X0-area.Min.X > area.Max.X-l.X1 {
			side = "R"
		}
		if len(out) > 0 {
			prev := &out[len(out)-1]
			if prev.Side == side && 10*(l.Y0-prev.Y1) < max(100, 9*h) && distance(l.X0, prev.Lines[0].X0) < max(30, 2*h) {
				prev.Lines = append(prev.Lines, l)
				prev.X0 = min(l.X0, prev.X0)
				prev.X1 = max(l.X1, prev.X1)
				prev.Y1 = max(l.Y1, prev.Y1)
				continue
			}
		}
		out = append(out, Bubble{Side: side, Lines: []OCRLine{l}, X0: l.X0, Y0: l.Y0, X1: l.X1, Y1: l.Y1, Anchor: lineAnchor(l)})
	}
	for i := range out {
		out[i].Text = joinText(out[i].Lines)
	}
	return out
}

func joinText(lines []OCRLine) string {
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = l.Text
	}
	return strings.Join(parts, "\n")
}

func splitSender(b *Bubble) {
	if b.Side != "L" || len(b.Lines) < 2 || b.Sender != "" || b.Lines[1].X0-b.Lines[0].X0 < 6 {
		return
	}
	label := b.Lines[0]
	b.Sender = strings.TrimSpace(label.Text)
	b.Label = &[4]int{label.X0, label.Y0, label.X1, label.Y1}
	b.Lines = b.Lines[1:]
	b.Text = joinText(b.Lines)
	b.Y0 = b.Lines[0].Y0
	b.X0 = b.Lines[0].X0
	b.Anchor = lineAnchor(b.Lines[0])
	for _, l := range b.Lines {
		b.X0 = min(b.X0, l.X0)
	}
}

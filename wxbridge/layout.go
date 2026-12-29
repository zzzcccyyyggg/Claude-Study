package wxbridge

import (
	"errors"
	"image"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// ChatLayout uses points relative to the top left of a window's content.
// Size belongs to the calibration. Moving the image is OK, scaling it is not.
type ChatLayout struct {
	Size   image.Point
	Title  image.Point
	MsgTL  image.Point
	MsgBR  image.Point
	Input  image.Point
	Search image.Point
}

func DefaultLayout() ChatLayout {
	return ChatLayout{
		Size:   image.Pt(1000, 800),
		Title:  image.Pt(330, 51),
		MsgTL:  image.Pt(324, 84),
		MsgBR:  image.Pt(970, 654),
		Input:  image.Pt(660, 712),
		Search: image.Pt(150, 52),
	}
}

var errChatLayout = errors.New("invalid chat layout or image bounds")
var errOCR = errors.New("invalid or excessive OCR input")

func validBounds(r image.Rectangle) bool {
	// Check coordinates before subtracting or multiplying dimensions.
	return !r.Empty() && r.Min.X >= -1<<26 && r.Min.Y >= -1<<26 && r.Max.X <= 1<<26 && r.Max.Y <= 1<<26 &&
		r.Dx() <= 8192 && r.Dy() <= 8192 && r.Dx()*r.Dy() <= 8<<20
}

// Regions returns the title and conversation rectangles in image coordinates.
func (c ChatLayout) Regions(window image.Rectangle) (image.Rectangle, image.Rectangle, error) {
	zero := image.Rectangle{}
	if !validBounds(window) || window.Size() != c.Size {
		return zero, zero, errChatLayout
	}
	for _, p := range []image.Point{c.Title, c.MsgTL, c.MsgBR, c.Input, c.Search} {
		if !p.In(window.Sub(window.Min)) {
			return zero, zero, errChatLayout
		}
	}
	messages := image.Rectangle{Min: c.MsgTL, Max: c.MsgBR}
	if messages.Empty() || c.Title.Y >= c.MsgTL.Y || c.Title.X < c.MsgTL.X-150 || c.Input.Y <= c.MsgBR.Y || c.Search.X >= c.MsgTL.X {
		return zero, zero, errChatLayout
	}
	t := c.Title.Add(window.Min)
	title := image.Rect(t.X-260, t.Y-20, t.X+260, t.Y+20).Intersect(window)
	return title, messages.Add(window.Min), nil
}

// OCRLine is an already recognized axis-aligned rectangle. Maxima are exclusive.
// Scores are probabilities. No model is loaded by this package.
type OCRLine struct {
	X0    int     `json:"x0"`
	Y0    int     `json:"y0"`
	X1    int     `json:"x1"`
	Y1    int     `json:"y1"`
	Text  string  `json:"text"`
	Score float64 `json:"score"`
}

func (l OCRLine) rect() image.Rectangle {
	return image.Rectangle{Min: image.Pt(l.X0, l.Y0), Max: image.Pt(l.X1, l.Y1)}
}

// Python rounds a binary float to the nearest decimal with ties to even.
// Rounding the product directly loses the sign of tiny differences at ties.
func threePlaces(v float64) float64 {
	x := v * 1000
	i, f := math.Modf(x)
	if f == 0.5 {
		switch d := math.FMA(v, 1000, -x); {
		case d < 0:
			return i / 1000
		case d > 0:
			return (i + 1) / 1000
		}
	}
	return math.RoundToEven(x) / 1000
}

func prepareOCR(region image.Rectangle, input []OCRLine) ([]OCRLine, error) {
	if len(input) > 512 {
		return nil, errOCR
	}
	lines := slices.Clone(input)
	budget := 128 << 10
	for i, l := range lines {
		if l.rect().Empty() || !l.rect().In(region) || l.Score < 0 || l.Score > 1 || math.IsNaN(l.Score) || len(l.Text) > budget || !utf8.ValidString(l.Text) {
			return nil, errOCR
		}
		budget -= len(l.Text)
		lines[i].Score = threePlaces(l.Score)
	}
	slices.SortStableFunc(lines, func(a, b OCRLine) int {
		if a.Y0 != b.Y0 {
			return a.Y0 - b.Y0
		}
		return a.X0 - b.X0
	})
	return lines, nil
}

// ReadChat accepts a window snapshot and the two sets of OCR lines expressed
// in its coordinate space. It only samples pixels from the message region.
func ReadChat(img image.Image, layout ChatLayout, titleLines, lines []OCRLine, group bool) (string, []Bubble, error) {
	if img == nil {
		return "", nil, errChatLayout
	}
	title, messages, err := layout.Regions(img.Bounds())
	if err != nil {
		return "", nil, err
	}
	head, err := prepareOCR(title, titleLines)
	if err != nil {
		return "", nil, err
	}
	slices.SortStableFunc(head, func(a, b OCRLine) int { return a.X0 - b.X0 })
	var parts []string
	for _, l := range head {
		if l.X1 > messages.Min.X-8 {
			parts = append(parts, l.Text)
		}
	}
	out, err := readBubbles(img, messages, lines, group)
	if err != nil {
		return "", nil, err
	}
	return strings.Join(parts, "\n"), out, nil
}

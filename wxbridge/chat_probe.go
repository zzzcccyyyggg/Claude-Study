package wxbridge

import (
	"image"
	"math"
	"strings"
	"unicode/utf8"
)

// ChatProbe excludes message text and pixels. Only a fixed vocabulary of
// interface labels may be emitted. Coordinates are window-relative.
type ChatProbe struct {
	Width      int                  `json:"width"`
	Height     int                  `json:"height"`
	Lines      []ChatDescriptor     `json:"ocrLines"`
	Anchors    map[string][]ChatBox `json:"anchors"`
	Vertical   []ChatEdge           `json:"verticalEdges"`
	Horizontal []ChatEdge           `json:"horizontalEdges"`
}

type ChatBox struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}
type ChatDescriptor struct {
	ChatBox
	Chars int     `json:"chars"`
	Score float64 `json:"score"`
	Word  string  `json:"word,omitempty"`
}
type ChatEdge struct {
	Position int `json:"position"`
	Strength int `json:"strength"`
}

func interfaceWord(raw string) string {
	word := chatComparison(raw)
	switch word {
	case "搜索", "search", "发送", "send", "转发", "forward", "引用", "quote", "复制", "copy", "删除", "delete", "多选", "multi-select",
		"login", "登录", "scantologin", "切换账号", "switchaccount", "仅传输文件", "transferfilesonly", "微信", "weixin",
		"chats", "聊天", "通讯录", "contacts", "收藏", "favorites", "朋友圈", "moments", "文件", "files", "表情", "emoji",
		"设置", "settings", "置顶", "pin", "消息免打扰", "mute":
		return word
	}
	return ""
}

func brightness(p shade) int {
	return (19595*int(p.r) + 38470*int(p.g) + 7471*int(p.b) + 32768) >> 16
}

// Average absolute differences across adjacent columns or rows. Resolve
// ties by the earliest index and retain peaks at least 24 pixels apart.
func strongest(profile []int, width, count int) []ChatEdge {
	out := []ChatEdge{}
	scale := int(math.Round(float64(1<<coeffBits) / float64(width)))
	for i, n := range profile {
		profile[i] = (n*scale + 1<<(coeffBits-1)) >> coeffBits
	}
	for len(out) < count {
		best := ChatEdge{}
		for pos := 8; pos < len(profile)-8; pos++ {
			if profile[pos] > best.Strength {
				best = ChatEdge{pos, profile[pos]}
			}
		}
		if best.Strength == 0 {
			break
		}
		out = append(out, best)
		clear(profile[max(0, best.Position-23):min(len(profile), best.Position+24)])
	}
	return out
}

func ProbeChat(img image.Image, lines []OCRLine) (ChatProbe, error) {
	if img == nil || !validBounds(img.Bounds()) {
		return ChatProbe{}, errChatLayout
	}
	area := img.Bounds()
	if _, err := prepareOCR(area, lines); err != nil {
		return ChatProbe{}, err
	}
	probe := ChatProbe{Width: area.Dx(), Height: area.Dy(), Lines: []ChatDescriptor{}, Anchors: map[string][]ChatBox{}}
	for _, l := range lines {
		box := ChatBox{l.X0 - area.Min.X, l.Y0 - area.Min.Y, l.X1 - l.X0, l.Y1 - l.Y0}
		word := interfaceWord(l.Text)
		if word != "" {
			probe.Anchors[word] = append(probe.Anchors[word], box)
		}
		probe.Lines = append(probe.Lines, ChatDescriptor{box, utf8.RuneCountInString(strings.TrimSpace(l.Text)), l.Score, word})
	}
	p := samplePanel(img, area)
	vertical, horizontal := make([]int, p.width-1), make([]int, p.height-1)
	last := make([]int, p.width)
	for y := range p.height {
		for x, v := range p.pixels[y*p.width : (y+1)*p.width] {
			g := brightness(v)
			if x > 0 {
				vertical[x-1] += distance(g, last[x-1])
			}
			if y > 0 {
				horizontal[y-1] += distance(g, last[x])
			}
			last[x] = g
		}
	}
	probe.Vertical = strongest(vertical, p.height, 5)
	probe.Horizontal = strongest(horizontal, p.width, 6)
	return probe, nil
}

// ChatSnapshot is a reduced grayscale observation only for change detection.
// Its pixels are private to this package and are never part of ChatProbe.
type ChatSnapshot struct{ grid [192 * 128]uint8 }

// filters handles reductions. For enlargement retain a two-pixel cubic
// radius rather than widening with the downsampling factor.
func chatFilters(from, to int) []taps {
	if from >= to {
		return filters(from, to)
	}
	out := make([]taps, to)
	for i := range to {
		center := (float64(i) + .5) * float64(from) / float64(to)
		lo, hi := max(0, int(center-1.5)), min(from, int(center+2.5))
		k := taps{start: lo, weights: make([]int, hi-lo)}
		sum := 0.0
		for j := lo; j < hi; j++ {
			sum += cubic(float64(j) + .5 - center)
		}
		for j := lo; j < hi; j++ {
			k.weights[j-lo] = int(math.Round(cubic(float64(j)+.5-center) / sum * (1 << coeffBits)))
		}
		out[i] = k
	}
	return out
}

func NewChatSnapshot(img image.Image) (*ChatSnapshot, error) {
	if img == nil || !validBounds(img.Bounds()) {
		return nil, errChatLayout
	}
	p := samplePanel(img, img.Bounds())
	xKernel, yKernel := chatFilters(p.width, 192), chatFilters(p.height, 128)
	rows := make([]shade, 192*p.height)
	for y := range p.height {
		row := p.pixels[y*p.width : (y+1)*p.width]
		for x, v := range row {
			g := uint8(brightness(v))
			row[x] = shade{g, g, g}
		}
		for x, k := range xKernel {
			rows[y*192+x] = convolve(row, 1, k)
		}
	}
	snap := &ChatSnapshot{}
	for y, k := range yKernel {
		for x := range 192 {
			snap.grid[y*192+x] = convolve(rows[x:], 192, k).r
		}
	}
	return snap, nil
}

func (s *ChatSnapshot) Changed(next *ChatSnapshot, input bool) bool {
	if s == nil || next == nil {
		return s != next
	}
	threshold := 3
	if input {
		threshold = 10
	}
	total := 0
	for i, v := range s.grid {
		if distance(int(v), int(next.grid[i])) > 24 {
			total++
		}
	}
	return total*1000 > threshold*len(s.grid)
}

// ChatPaste classifies supplied input-region samples spaced 400 ms apart.
// Two similar non-empty observations establish stability. A changing final
// sample is sufficient only after all 30 samples have been observed.
func ChatPaste(empty *ChatSnapshot, polls []*ChatSnapshot) string {
	if empty == nil {
		return "invalid"
	}
	var last *ChatSnapshot
	for _, cur := range polls[:min(len(polls), 30)] {
		if cur == nil {
			return "invalid"
		}
		if !empty.Changed(cur, true) {
			last = nil
			continue
		}
		if last != nil && !last.Changed(cur, true) {
			return "pasted"
		}
		last = cur
	}
	if len(polls) < 30 {
		return "pending"
	}
	if last != nil {
		return "pasted"
	}
	return "not-pasted"
}

package wxbridge

import (
	"image"
	"slices"
	"strings"
)

// ChatWindow is a supplied synthetic candidate, never an operating-system
// identifier. Name is the application caption, Title the recognized chat.
type ChatWindow struct {
	Name    string
	Bounds  image.Rectangle
	Client  bool
	Visible bool
	Title   string
	Words   []string
}

// SelectChatWindow returns the position of a candidate in the input slice.
// Prefer the first main caption over the largest eligible client window.
func SelectChatWindow(windows []ChatWindow) int {
	choice, size := -1, 0
	for i, w := range windows {
		r := w.Bounds
		if !w.Client || !w.Visible || !validBounds(r) || r.Dx() <= 50 || r.Dy() <= 50 {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(w.Name)) {
		case "weixin", "wechat", "微信":
			return i
		}
		if area := r.Dx() * r.Dy(); area > size {
			choice, size = i, area
		}
	}
	return choice
}

// CheckChatWindow checks calibration and the exact selected peer after
// selection. Other recognized chats need no login-screen heuristic.
func (b *Bridge) CheckChatWindow(windows []ChatWindow, layout ChatLayout, peer string) (int, string) {
	idx := SelectChatWindow(windows)
	if idx < 0 {
		return -1, "no-window"
	}
	w := windows[idx]
	_, _, err := layout.Regions(w.Bounds)
	if err == nil {
		b.mu.Lock()
		p := b.selected(w.Title)
		b.mu.Unlock()
		if p != nil {
			if p.name == peer {
				return idx, "ready"
			}
			return idx, "other-chat"
		}
	}
	text := strings.ToLower(strings.Join(w.Words, " "))
	for _, word := range []string{"扫码", "二维码", "登录", "scan", "login", "log in", "qr code"} {
		if strings.Contains(text, word) {
			return idx, "logged-out"
		}
	}
	if err != nil {
		return idx, "needs-calibration"
	}
	return idx, "other-chat"
}

// ListRegion and InputRegion keep translated window coordinates.
func (l ChatLayout) ListRegion(window image.Rectangle) (image.Rectangle, error) {
	_, body, err := l.Regions(window)
	if err != nil || body.Min.X-4 <= window.Min.X+56 || window.Dy() <= 76 {
		return image.Rectangle{}, errChatLayout
	}
	return image.Rect(window.Min.X+56, window.Min.Y+72, body.Min.X-4, window.Max.Y-4), nil
}
func (l ChatLayout) InputRegion(window image.Rectangle) (image.Rectangle, error) {
	_, body, err := l.Regions(window)
	if err != nil || body.Max.Y+4 >= window.Max.Y {
		return image.Rectangle{}, errChatLayout
	}
	return image.Rect(body.Min.X, body.Max.Y+4, body.Max.X, window.Max.Y), nil
}

// GroupRows returns up to three suggested row indices, in reading order.
// The list may display a group with or without its participant count.
// Candidates are hints. Only the resulting title can establish the chat.
func GroupRows(group string, lines []OCRLine) []int {
	if !validLabel(group) || len(lines) > 512 {
		return nil
	}
	var ids []int
	want := groupCore(group)
	for i, line := range lines {
		if groupListHint(want, line.Text) {
			ids = append(ids, i)
		}
	}
	slices.SortStableFunc(ids, func(i, j int) int {
		if lines[i].Y0 < lines[j].Y0 {
			return -1
		}
		if lines[i].Y0 > lines[j].Y0 {
			return 1
		}
		return 0
	})
	return ids[:min(3, len(ids))]
}

func matchesGroupHint(want, line string) bool {
	if want == "" || len(line) > 1024 {
		return false
	}
	for range 2 {
		line = clockSuffix.ReplaceAllString(strings.TrimSpace(line), "")
	}
	if match := groupTitle.FindStringSubmatch(line); match != nil {
		line = match[1]
	}
	got := core(line)
	return got == want || nearName(want, got)
}

// Red badges are counted over the area to the left of a list label.
// Use integral sums so overlapping candidate rows need no repeated scans.
func (p *panel) badges() func(OCRLine) bool {
	stride := p.width + 1
	sums := make([]uint32, stride*(p.height+1))
	for y := range p.height {
		var red uint32
		for x, v := range p.pixels[y*p.width : (y+1)*p.width] {
			if v.r > 200 && v.g < 130 && v.b < 130 {
				red++
			}
			sums[(y+1)*stride+x+1] = red + sums[y*stride+x+1]
		}
	}
	return func(l OCRLine) bool {
		x := l.X0 - p.area.Min.X - 2
		if x < 8 {
			return false
		}
		h := l.Y1 - l.Y0
		y0 := max(0, l.Y0-p.area.Min.Y-h)
		y1 := min(p.height, l.Y1-p.area.Min.Y+2*h)
		return sums[y1*stride+x]-sums[y0*stride+x] >= 12
	}
}

func mentionedNear(lines []OCRLine, row OCRLine) bool {
	top, end := row.Y0-2, row.Y1+2*(row.Y1-row.Y0)
	var words strings.Builder
	for _, l := range lines {
		if l.Y0 > end {
			break
		}
		if l.Y0 >= top {
			words.WriteString(l.Text)
		}
	}
	s := chatComparison(words.String())
	return strings.Contains(s, "有人@我") || strings.Contains(s, "mentioned")
}

// UnreadChats scans the cropped list, never the message panel. Private
// candidates follow screen order. Mentioned groups follow roster order.
func (b *Bridge) UnreadChats(img image.Image, lines []OCRLine) ([]string, error) {
	return b.unreadChats(img, lines, false)
}

// UnreadChatsLegacy preserves recorded list decisions made before the
// common title rules were shared by list recognition and diagnostics.
func (b *Bridge) UnreadChatsLegacy(img image.Image, lines []OCRLine) ([]string, error) {
	return b.unreadChats(img, lines, true)
}

func (b *Bridge) unreadChats(img image.Image, lines []OCRLine, legacy bool) ([]string, error) {
	if img == nil || !validBounds(img.Bounds()) {
		return nil, errChatLayout
	}
	lines, err := prepareOCR(img.Bounds(), lines)
	if err != nil {
		return nil, err
	}
	hasBadge := samplePanel(img, img.Bounds()).badges()
	b.mu.Lock()
	defer b.mu.Unlock()
	candidate, groupHint := b.ocrCandidate, groupListHint
	if legacy {
		candidate, groupHint = b.selectRoute, matchesGroupHint
	}
	out := []string{}
	for _, l := range lines {
		if !hasBadge(l) {
			continue
		}
		p := candidate(l.Text)
		if p != nil && !p.group() && !slices.Contains(out, p.name) {
			out = append(out, p.name)
		}
	}
	// Do not suggest two different groups that collapse to the same
	// comparison key. Existing rosters remain loadable for exact peers.
	var groups map[string]*route
	if !legacy {
		groups = make(map[string]*route)
		for _, p := range b.routes {
			if p.group() {
				key := groupCore(p.name)
				if _, found := groups[key]; found {
					groups[key] = nil
				} else {
					groups[key] = p
				}
			}
		}
	}
	for _, p := range b.routes {
		if !p.group() {
			continue
		}
		want := p.title
		if !legacy {
			want = groupCore(p.name)
			if groups[want] != p {
				continue
			}
		}
		for _, l := range lines {
			if groupHint(want, l.Text) && mentionedNear(lines, l) {
				out = append(out, p.name)
				break
			}
		}
	}
	return out, nil
}

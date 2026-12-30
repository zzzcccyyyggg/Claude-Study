package wxbridge

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// GroupDiagRequest describes observations, never actions on a real desktop.
// Each selected step has its own frame. No conclusion here authorizes routing.
type GroupDiagRequest struct {
	Group string           `json:"group"`
	Read  *GroupReadSample `json:"read,omitempty"`
	At    *GroupAtSample   `json:"at,omitempty"`
	Card  *GroupCardSample `json:"card,omitempty"`
	Send  *GroupSendSample `json:"send,omitempty"`
}

type GroupReadSample struct {
	Title     string    `json:"title"`
	Initial   *string   `json:"initial,omitempty"`
	Reread    *string   `json:"reread,omitempty"`
	Names     string    `json:"names"`
	Lines     []OCRLine `json:"lines"`
	Bubbles   []Bubble  `json:"bubbles"`
	Seconds   float64   `json:"seconds"`
	Duplicate string    `json:"duplicate,omitempty"`
	After     []OCRLine `json:"after,omitempty"`
	Remark    string    `json:"remark,omitempty"`
}

type GroupDiagBubble struct {
	Bubble
	LabelOnly bool `json:"labelOnly,omitempty"`
}

// Coordinates are absolute like OCR lines. Unspecified pixels are black.
type GroupBadgePixel struct {
	X int   `json:"x"`
	Y int   `json:"y"`
	R uint8 `json:"r"`
	G uint8 `json:"g"`
	B uint8 `json:"b"`
}

type GroupAtSample struct {
	Self    string            `json:"self"`
	Bubbles []GroupDiagBubble `json:"bubbles"`
	Copied  *string           `json:"copied,omitempty"`
	Retry   *string           `json:"retry,omitempty"`
	Manual  bool              `json:"manual,omitempty"`
	List    []OCRLine         `json:"list"`
	Origin  [2]int            `json:"origin"`
	Pixels  []GroupBadgePixel `json:"pixels,omitempty"`
	Muted   string            `json:"muted,omitempty"`
}

type GroupCardSample struct {
	Known   string    `json:"known"`
	Bubbles []Bubble  `json:"bubbles"`
	Left    int       `json:"left,omitempty"`
	Lines   []OCRLine `json:"lines"`
	Seconds float64   `json:"seconds"`
}

type GroupSendSample struct {
	Who     string `json:"who"`
	Confirm string `json:"confirm"`
	Changed bool   `json:"changed"`
	Real    string `json:"real"`
}

type GroupDiagReport struct {
	Read            *GroupReadReport  `json:"read,omitempty"`
	At              *GroupAtReport    `json:"at,omitempty"`
	Card            *GroupCardReport  `json:"card,omitempty"`
	Send            *GroupSendReport  `json:"send,omitempty"`
	Rows            [][3]string       `json:"rows"`
	Verdicts        map[string]string `json:"verdicts"`
	ManualSelection bool              `json:"manualSelection,omitempty"`
	Sparse          bool              `json:"sparse,omitempty"`
	CopyAttempts    [][2]int          `json:"copyAttempts,omitempty"`
	CardAnchor      *[2]int           `json:"cardAnchor,omitempty"`
}

type GroupReadReport struct {
	TitleHasCount     bool                       `json:"titleHasCount"`
	TitleOK           bool                       `json:"titleOk"`
	MemberCount       *int                       `json:"memberCount"`
	TitleMatchesGroup bool                       `json:"titleMatchesGroup"`
	OCRLines          int                        `json:"ocrLines"`
	Bubbles           int                        `json:"bubbles"`
	OCRSeconds        float64                    `json:"ocrSeconds"`
	Labels            map[string]GroupLabelStats `json:"labels"`
	DuplicateName     *GroupDuplicate            `json:"duplicateName,omitempty"`
	RemarkOrGroupNick string                     `json:"remarkOrGroupNick,omitempty"`
}

type GroupLabelStats struct {
	Hits               int      `json:"hits"`
	Exact              int      `json:"exact"`
	HeightRatio        *float64 `json:"heightRatio"`
	XOffset            *int     `json:"xOffset"`
	Merged             int      `json:"merged"`
	BubbleStartsWithIt bool     `json:"bubbleStartsWithIt"`
}

type GroupDuplicate struct {
	Hits   int `json:"hits"`
	Before int `json:"before"`
}

type GroupAtReport struct {
	FoundBubble bool `json:"foundBubble"`
	*GroupCopyReport
	SwitchedBy     string   `json:"switchedBy,omitempty"`
	ListRowFound   bool     `json:"listRowFound"`
	ListWords      []string `json:"listWords"`
	RedBadgePixels *int     `json:"redBadgePixels,omitempty"`
	Muted          string   `json:"muted,omitempty"`
}

type GroupCopyReport struct {
	OCRStartsWithAt bool        `json:"ocrStartsWithAt"`
	Copied          bool        `json:"copied"`
	CopyForm        MentionForm `json:"copyForm"`
	CopyAnchor      *string     `json:"copyAnchor"`
	BubbleLines     int         `json:"bubbleLines"`
	CopyShape       []string    `json:"copyShape"`
	OCRHasSeparator bool        `json:"ocrHasSeparator"`
}

type GroupCardReport struct {
	Words        []string `json:"words"`
	WXIDReadable *string  `json:"wxidReadable"`
	OCRSeconds   float64  `json:"ocrSeconds"`
}

type GroupSendReport struct {
	ConfirmedOnScreen bool    `json:"confirmedOnScreen"`
	RealMention       *string `json:"realMention"`
}

// Limit aggregate work as the same rows may be compared with several names.
type groupBudget int

func (b *groupBudget) words(s string) bool {
	*b -= groupBudget(len(s))
	return *b >= 0 && len(s) <= 16<<10 && utf8.ValidString(s)
}

func groupCoord(v int) bool { return v >= -65536 && v <= 65536 }

func (b *groupBudget) lines(lines []OCRLine) bool {
	if len(lines) > 1024 {
		return false
	}
	for _, l := range lines {
		if !b.words(l.Text) || !groupCoord(l.X0) || !groupCoord(l.X1) || !groupCoord(l.Y0) || !groupCoord(l.Y1) ||
			l.X1 < l.X0 || l.Y1 < l.Y0 {
			return false
		}
	}
	return true
}

func (b *groupBudget) bubble(v Bubble) bool {
	*b -= groupBudget(64 + 16*len(v.Lines))
	return b.words(v.Text) && b.words(v.Sender) && groupCoord(v.X0) && groupCoord(v.Y0) &&
		groupCoord(v.Anchor[0]) && groupCoord(v.Anchor[1]) && b.lines(v.Lines)
}

func (b *groupBudget) frame(lines []OCRLine, bubbles []Bubble, seconds float64) bool {
	if !(seconds >= 0 && seconds <= 86400) || len(bubbles) > 512 || !b.lines(lines) {
		return false
	}
	for _, v := range bubbles {
		if !b.bubble(v) {
			return false
		}
	}
	return true
}

func (b *groupBudget) optional(s *string) bool { return s == nil || b.words(*s) }

func (b *groupBudget) mention(a *GroupAtSample) bool {
	if len(a.Self) > 256 || !b.words(a.Self) || !b.optional(a.Copied) || !b.optional(a.Retry) ||
		len(a.Bubbles) > 512 || !b.lines(a.List) || !groupCoord(a.Origin[0]) || !groupCoord(a.Origin[1]) || len(a.Pixels) > 16384 {
		return false
	}
	for _, v := range a.Bubbles {
		if !b.bubble(v.Bubble) {
			return false
		}
	}
	points := make(map[[2]int]bool, len(a.Pixels))
	for _, p := range a.Pixels {
		key := [2]int{p.X, p.Y}
		if !groupCoord(p.X) || !groupCoord(p.Y) || points[key] {
			return false
		}
		points[key] = true
	}
	return true
}

func DiagnoseGroup(q GroupDiagRequest) (GroupDiagReport, error) {
	var b groupBudget = 256 << 10
	var r GroupDiagReport
	if strings.TrimFunc(q.Group, modelSpace) == "" || len(q.Group) > 256 || !b.words(q.Group) ||
		q.Read == nil && q.At == nil && q.Card == nil && q.Send == nil {
		return r, errSample
	}
	if s := q.Read; s != nil {
		if !b.words(s.Names) || !b.words(s.Duplicate) || !b.words(s.Title) || !b.optional(s.Initial) || !b.optional(s.Reread) ||
			!b.frame(s.Lines, s.Bubbles, s.Seconds) || !b.lines(s.After) {
			return GroupDiagReport{}, errSample
		}
		names := groupNames(s.Names)
		if len(names) > 64 {
			return GroupDiagReport{}, errSample
		}
		r.read(q.Group, s, names)
	}
	if a := q.At; a != nil {
		if !b.mention(a) {
			return GroupDiagReport{}, errSample
		}
		r.mention(q.Group, a)
	}
	if c := q.Card; c != nil {
		if !b.frame(c.Lines, c.Bubbles, c.Seconds) || !groupCoord(c.Left) || !b.words(c.Known) || !r.card(c) {
			return GroupDiagReport{}, errSample
		}
	}
	if s := q.Send; s != nil {
		if !b.words(s.Who) || s.Who == "" || !strings.EqualFold(s.Confirm, "y") {
			return GroupDiagReport{}, errSample
		}
		r.Send = &GroupSendReport{ConfirmedOnScreen: s.Changed}
		switch s.Real {
		case "真", "普通", "不确定":
			v := s.Real
			r.Send.RealMention = &v
		}
	}
	r.summarize()
	return r, nil
}

// FormatFloat rounds the actual binary value at decimal precision, matching
// round(x, 2) even where rounding x*100 would turn a near tie into a tie.
func groupRound(v float64) float64 {
	n, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'f', 2, 64), 64)
	return n
}

func groupNames(s string) []string {
	names := []string{}
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(",，、;；\n", r) }) {
		if n := strings.TrimFunc(p, modelSpace); n != "" {
			names = append(names, n)
		}
	}
	return names
}

const groupSpace = `[\s\p{Z}\x0b\x1c-\x1f\x{85}]`

var (
	diagCount = regexp.MustCompile(`^(.*?)` + groupSpace + `*[(（\[]` + groupSpace + `*(\p{Nd}{1,4})` + groupSpace + `*[)）\]]$`)
	diagTime  = regexp.MustCompile(`(?i)` + groupSpace + `*(?:\p{Nd}{1,2}:\p{Nd}{2}|前天|昨天|yesterday|(?:周|星期)[一二三四五六日天]|mon|tue|wed|thu|fri|sat|sun|\p{Nd}{2,4}/\p{Nd}{1,2}(?:/\p{Nd}{1,2})?)` + groupSpace + `*$`)
)

func groupCore(text string) string {
	text = strings.TrimFunc(text, modelSpace)
	for range 2 {
		text = diagTime.ReplaceAllString(text, "")
	}
	return strings.TrimFunc(ComparisonText(text), func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsNumber(c) })
}

func diagSplitTitle(text string) (string, *int) {
	for _, line := range strings.Split(text, "\n") {
		m := diagCount.FindStringSubmatch(strings.TrimFunc(line, modelSpace))
		if m == nil || groupCore(m[1]) == "" {
			continue
		}
		n := 0
		for _, d := range m[2] {
			base := d
			for unicode.IsDigit(base - 1) {
				base--
			}
			n = n*10 + int((d-base)%10)
		}
		return strings.TrimFunc(m[1], modelSpace), &n
	}
	return "", nil
}

type groupPieces []string

func diagPieces(text string) groupPieces {
	if _, count := diagSplitTitle(text); count != nil {
		return nil
	}
	pieces := strings.Split(text, "\n")
	if len(pieces) > 1 {
		pieces = append(pieces, strings.Join(pieces, " "))
	}
	for i, p := range pieces {
		pieces[i] = groupCore(p)
	}
	return pieces
}

func (g groupPieces) matches(core string) bool {
	if core == "" {
		return false
	}
	for _, p := range g {
		if core == p || p != "" && nearName(core, p) {
			return true
		}
	}
	return false
}

func diagTitleOK(group, title string) bool {
	name, n := diagSplitTitle(title)
	return n != nil && diagPieces(name).matches(groupCore(group))
}

func groupLabel(i int) string { return "成员" + strconv.Itoa(i+1) }

func (r *GroupDiagReport) read(group string, s *GroupReadSample, names []string) {
	first, second := s.Title, s.Title
	if s.Initial != nil {
		first = *s.Initial
	}
	if s.Reread != nil {
		second = *s.Reread
	}
	r.ManualSelection = !diagTitleOK(group, first)
	_, count := diagSplitTitle(s.Title)
	d := &GroupReadReport{TitleHasCount: count != nil, MemberCount: count, TitleOK: diagTitleOK(group, second),
		TitleMatchesGroup: diagTitleOK(group, s.Title), OCRLines: len(s.Lines), Bubbles: len(s.Bubbles),
		OCRSeconds: groupRound(s.Seconds), Labels: map[string]GroupLabelStats{}}
	r.Read = d
	switch s.Remark {
	case "备注", "群昵称", "不确定":
		d.RemarkOrGroupNick = s.Remark
	}
	r.Sparse = d.OCRLines < 6 || d.Bubbles < 3
	left := math.MaxInt
	var heights []int
	var parts []groupPieces
	for _, l := range s.Lines {
		left = min(left, l.X0)
		if l.Y1 > l.Y0 {
			heights = append(heights, l.Y1-l.Y0)
		}
		parts = append(parts, diagPieces(l.Text))
	}
	median := 0.0
	if n := len(heights); n > 0 {
		slices.Sort(heights)
		median = float64(heights[n/2]+heights[(n-1)/2]) / 2
	}
	if s.Duplicate != "" {
		dup := groupCore(s.Duplicate)
		d.DuplicateName = &GroupDuplicate{}
		for _, l := range s.After {
			if diagPieces(l.Text).matches(dup) {
				d.DuplicateName.Hits++
			}
		}
	}
	for i, name := range names {
		want, lower := groupCore(name), outputLower(name)
		var stats GroupLabelStats
		h, x := 0, 0
		for j, l := range s.Lines {
			if parts[j].matches(want) {
				stats.Hits++
				if strings.TrimFunc(l.Text, modelSpace) == name {
					stats.Exact++
				}
				h += l.Y1 - l.Y0
				x += l.X0 - left
			} else if strings.Contains(outputLower(l.Text), lower) {
				stats.Merged++
			}
		}
		if stats.Hits > 0 {
			off := x / stats.Hits
			stats.XOffset = &off
			if median > 0 {
				ratio := groupRound(float64(h) / float64(stats.Hits) / median)
				stats.HeightRatio = &ratio
			}
		}
		for _, v := range s.Bubbles {
			if strings.HasPrefix(outputLower(strings.TrimFunc(v.Text, modelSpace)), lower) {
				stats.BubbleStartsWithIt = true
				break
			}
		}
		d.Labels[groupLabel(i)] = stats
		if d.DuplicateName != nil && outputLower(s.Duplicate) == lower {
			d.DuplicateName.Before += stats.Hits
		}
	}
}

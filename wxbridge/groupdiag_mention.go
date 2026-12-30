package wxbridge

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var groupListWords = [][]string{
	{"有人@我", "有人@我", "有人@", "@我", "youwerementioned", "mentioned"},
	{"草稿", "草稿", "draft"},
	{"条", "条新消息", "条消息", "newmessage"},
	{"免打扰", "免打扰", "muted", "donotdisturb"},
	{"[", "["},
}

var groupCardWords = [][]string{
	{"微信号", "微信号", "微信", "wechat", "id"},
	{"昵称", "昵称", "name"},
	{"地区", "地区", "region"},
	{"备注", "备注", "remark"},
	{"发消息", "发消息", "message"},
	{"朋友圈", "朋友圈", "moments"},
}

func groupWords(lines []string, vocab [][]string) []string {
	joined := outputLower(strings.ReplaceAll(strings.Join(lines, "\n"), " ", ""))
	words := []string{}
	for _, entry := range vocab {
		for _, variant := range entry[1:] {
			if strings.Contains(joined, variant) {
				words = append(words, entry[0])
				break
			}
		}
	}
	return words
}

// Like the original diagnostic, find the position in the lowercase copy but
// collect separators from the source. Case expansion can change that offset.
func groupMentionForm(text, name string) MentionForm {
	f := MentionForm{Separator: []int{}}
	if name == "" {
		return f
	}
	lower, n := outputLower(text), outputLower(name)
	pre, _, found := strings.Cut(lower, "@"+n)
	if !found {
		f.NameWithoutAt = strings.Contains(lower, n)
		return f
	}
	f.Found = true
	f.Attached = true
	offset := utf8.RuneCountInString(pre) + 1 + utf8.RuneCountInString(name)
	for i, c := range []rune(text) {
		if i < offset {
			continue
		}
		if !modelSpace(c) {
			break
		}
		f.Separator = append(f.Separator, int(c))
	}
	return f
}

func groupShape(text string) []string {
	shape := MentionShape(text)
	// Python also treats the ASCII information separators as whitespace.
	_, tail, _ := strings.Cut(text, "@")
	for i, c := range []rune(tail) {
		if i >= len(shape) {
			break
		}
		if modelSpace(c) {
			shape[i] = "S:" + strconv.Itoa(int(c))
		}
	}
	return shape
}

func (r *GroupDiagReport) mention(group string, a *GroupAtSample) {
	d := &GroupAtReport{}
	r.At = d
	want := strings.ReplaceAll(outputLower(a.Self), " ", "")
	// The last candidate wins even if it is on the right. Unlike the
	// production message gate this step measures OCR, not sender authority.
	for i := len(a.Bubbles) - 1; i >= 0; i-- {
		v := a.Bubbles[i]
		b := v.Bubble
		if v.LabelOnly && b.Side == "L" && b.Sender == "" && len(b.Lines) == 1 {
			continue
		}
		splitSender(&b)
		if !strings.Contains(b.Text, "@") || !strings.Contains(strings.ReplaceAll(outputLower(b.Text), " ", ""), want) {
			continue
		}
		d.FoundBubble = true
		c := &GroupCopyReport{OCRStartsWithAt: strings.HasPrefix(strings.TrimFunc(b.Text, modelSpace), "@"), BubbleLines: len(b.Lines)}
		d.GroupCopyReport = c
		// Spaces may occur before the name. Its own spaces remain literal.
		// Match non-space via an explicit complement; Go's \S is ASCII-only.
		sep := regexp.MustCompile(`(?i)@` + groupSpace + `*` + regexp.QuoteMeta(a.Self) + groupSpace + `+[^\s\p{Z}\x0b\x1c-\x1f\x{85}]`)
		c.OCRHasSeparator = sep.MatchString(b.Text)
		copied, anchor := a.Copied, "first"
		r.CopyAttempts = append(r.CopyAttempts, b.Anchor)
		if copied == nil && len(b.Lines) > 1 {
			copied, anchor = a.Retry, "last"
			r.CopyAttempts = append(r.CopyAttempts, lineAnchor(b.Lines[len(b.Lines)-1]))
		}
		raw := ""
		if copied != nil {
			raw = *copied
			c.Copied = true
			c.CopyAnchor = &anchor
		}
		c.CopyForm = groupMentionForm(raw, a.Self)
		c.CopyShape = groupShape(raw)
		break
	}
	if a.Manual {
		d.SwitchedBy = "manual"
	}
	if a.Muted == "是" || a.Muted == "否" {
		d.Muted = a.Muted
	}
	name := groupCore(group)
	var nearby []string
	for _, row := range a.List {
		if !diagPieces(row.Text).matches(name) {
			continue
		}
		d.ListRowFound = true
		h := row.Y1 - row.Y0
		for _, line := range a.List {
			if row.Y0-h <= line.Y0 && line.Y0 <= row.Y1+3*h {
				nearby = append(nearby, line.Text)
			}
		}
		red := 0
		left, top := a.Origin[0], max(a.Origin[1], row.Y0-h)
		right, bottom := max(left+1, row.X0-2), row.Y1+2*h
		for _, p := range a.Pixels {
			if p.X >= left && p.X < right && p.Y >= top && p.Y < bottom && p.R > 200 && p.G < 130 && p.B < 130 {
				red++
			}
		}
		d.RedBadgePixels = &red
		break
	}
	d.ListWords = groupWords(nearby, groupListWords)
}

var groupWXID = regexp.MustCompile(`[a-z0-9_-]{4,}`)

func groupCompact(text string) string {
	return outputLower(strings.Map(func(c rune) rune {
		if modelSpace(c) {
			return -1
		}
		return c
	}, text))
}

func groupAccuracy(known string, lines []string) *string {
	want := []rune(groupCompact(known))
	if len(want) == 0 {
		return nil
	}
	result := "none"
	for _, line := range lines {
		for _, id := range groupWXID.FindAllString(groupCompact(line), -1) {
			if len(id) != len(want) {
				continue
			}
			delta := 0
			for i, c := range want {
				if rune(id[i]) != c {
					delta++
				}
			}
			if delta == 0 {
				result = "exact"
				return &result
			}
			if delta == 1 {
				result = "one-off"
			}
		}
	}
	return &result
}

func (r *GroupDiagReport) card(c *GroupCardSample) bool {
	for i := len(c.Bubbles) - 1; i >= 0; i-- {
		b := c.Bubbles[i]
		if b.Side != "L" {
			continue
		}
		r.CardAnchor = &[2]int{max(c.Left+8, b.X0-28), b.Y0 + 14}
		texts := make([]string, len(c.Lines))
		for j, v := range c.Lines {
			texts[j] = v.Text
		}
		r.Card = &GroupCardReport{Words: groupWords(texts, groupCardWords), WXIDReadable: groupAccuracy(c.Known, texts), OCRSeconds: groupRound(c.Seconds)}
		return true
	}
	return false
}

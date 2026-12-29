package wxbridge

import (
	"strconv"
	"strings"
	"unicode"
)

var diagnosticSteps = [...]string{"env", "ocrtest", "state", "calibrate", "probe", "send", "notify_front", "notify_back", "read", "files_send", "files_read", "mem", "report"}

// Parse step numbers in menu order. A valid two-digit number has priority
// over recovery of swallowed separators (e.g. "459" for "4,5,9").
func DiagnosticSteps(answer string) ([]string, error) {
	seen := [len(diagnosticSteps)]bool{}
	parts := strings.FieldsFunc(answer, func(c rune) bool { return c == ',' || c == '，' || c == '、' || unicode.IsSpace(c) })
	if len(parts) == 0 {
		return nil, errSample
	}
	for _, part := range parts {
		digits := strings.Map(func(c rune) rune {
			if c < 128 || !unicode.IsDigit(c) {
				return c
			}
			// Unicode decimal digit sets are contiguous groups of ten.
			start := c
			for unicode.IsDigit(start - 1) {
				start--
			}
			return '0' + (c-start)%10
		}, part)
		if len(digits) > 128 || strings.IndexFunc(digits, func(c rune) bool { return c < '0' || c > '9' }) >= 0 {
			return nil, errSample
		}
		if n, e := strconv.Atoi(digits); e == nil && n >= 1 && n <= len(diagnosticSteps) {
			seen[n-1] = true
			continue
		}
		for _, v := range part {
			if v < '1' || v > '9' {
				return nil, errSample
			}
			seen[v-'1'] = true
		}
	}
	out := []string{}
	for i, ok := range seen {
		if ok {
			out = append(out, diagnosticSteps[i])
		}
	}
	return out, nil
}

func WindowState(lines []string, width int) string {
	text := ComparisonText(strings.Join(lines, " "))
	if width >= 600 && (strings.Contains(text, "search") || strings.Contains(text, "搜索")) {
		return "主界面"
	}
	for _, token := range []string{"login", "登录", "进入微信", "enterweixin", "enterwechat", "切换账号", "switchaccount", "transferfilesonly", "仅传输文件"} {
		if strings.Contains(text, token) {
			return "登录界面"
		}
	}
	return "未知"
}

type MentionForm struct {
	Found         bool  `json:"found"`
	Separator     []int `json:"separator"`
	Attached      bool  `json:"attached"`
	NameWithoutAt bool  `json:"nameWithoutAt,omitempty"`
}

func InspectMention(text, name string) MentionForm {
	v := MentionForm{Separator: []int{}}
	if name == "" {
		return v
	}
	lower := strings.ToLower(text)
	name = strings.ToLower(name)
	_, rest, ok := strings.Cut(lower, "@"+name)
	if !ok {
		v.NameWithoutAt = strings.Contains(lower, name)
		return v
	}
	v.Found = true
	v.Attached = true
	for _, c := range rest {
		if !unicode.IsSpace(c) {
			break
		}
		v.Separator = append(v.Separator, int(c))
	}
	return v
}

func MentionShape(text string) []string {
	_, tail, ok := strings.Cut(text, "@")
	if !ok {
		return nil
	}
	out := []string{}
	for _, c := range tail {
		if len(out) >= 16 {
			break
		}
		category := "P:" + strconv.Itoa(int(c))
		switch {
		case unicode.IsSpace(c):
			category = "S:" + strconv.Itoa(int(c))
		case unicode.IsLetter(c):
			category = "L"
		case unicode.IsNumber(c):
			category = "N"
		}
		out = append(out, category)
	}
	return out
}

type NotifyEvent struct {
	AtMS     int    `json:"at_ms"`
	Replaces uint32 `json:"replaces,omitempty"`
	Body     string `json:"body"`
}

type NotifyReport struct {
	Expected int      `json:"expected"`
	Received int      `json:"received"`
	Complete int      `json:"complete"`
	Merged   int      `json:"merged"`
	IDs      []uint32 `json:"ids"`
	EndMS    int      `json:"end_ms"`
}

func normNotice(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff':
			return -1
		}
		return r
	}, s)
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), "\n")
	for i, v := range lines {
		lines[i] = strings.TrimRightFunc(v, unicode.IsSpace)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// One foreground or background round. Times are relative to the start.
// The first 500 ms check after the sixth event starts a 3 s grace period.
func SummarizeNotifications(input []NotifyEvent, samples []string) (NotifyReport, error) {
	if len(input) > 1024 || len(samples) > 128 {
		return NotifyReport{}, errSample
	}
	r := NotifyReport{Expected: 6, IDs: []uint32{}, EndMS: 180000}
	reference := map[string]string{}
	for _, s := range samples {
		key := ComparisonText(s)
		if _, ok := reference[key]; key != "" && !ok {
			reference[key] = normNotice(s)
		}
	}
	last := 0
	for _, n := range input {
		if n.AtMS < last {
			return NotifyReport{}, errSample
		}
		last = n.AtMS
		if n.AtMS >= r.EndMS {
			continue
		}
		r.Received++
		id := n.Replaces
		if id == 0 {
			id = uint32(r.Received)
		}
		r.IDs = append(r.IDs, id)
		if r.Received == r.Expected {
			r.EndMS = min(r.EndMS, max(1, (n.AtMS+499)/500)*500+3000)
		}
		if strings.Contains(n.Body, "条]") || strings.Contains(strings.ToLower(n.Body), "messages]") {
			r.Merged++
		}
		if s, ok := reference[ComparisonText(n.Body)]; ok && s == normNotice(n.Body) {
			r.Complete++
		}
	}
	return r, nil
}

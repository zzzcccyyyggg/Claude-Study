package wxbridge

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	groupTitle  = regexp.MustCompile("^(.+?)[\\p{Zs}\\t]*[(（\\[]\\s*[0-9０-９]{1,4}\\s*[])）]$")
	clockSuffix = regexp.MustCompile("(?i)\\s*(?:[0-9]{1,2}:[0-9]{2}|前天|昨天|yesterday|(?:周|星期)[一二三四五六日天]|mon|tue|wed|thu|fri|sat|sun|[0-9]{2,4}/[0-9]{1,2}(?:/[0-9]{1,2})?)$")
	placeholder = regexp.MustCompile("^\\[\\s*(?:文件|图片|语音|视频|动画表情|表情|位置|链接|小程序|聊天记录|视频号|名片|语音通话|视频通话|音乐|转账|红包|Image|Photo|File|Voice|Video|Link|Location|Sticker|Chat History|Contact Card|Mini Program|Transfer|Red Packet|Voice Call|Video Call)\\s*\\]$")
	quoteAuthor = regexp.MustCompile("^「?[^:：\\n]{1,20}[:：]")
)

// Use exact labels for both OCR comparison and delivery. Treat ordinary
// bracketed text such as [OK], [WIP], or an array index as message content.
var emojiCodes = func() *strings.Replacer {
	const labels = `
		微笑 笑脸 愉快 得意 破涕为笑 偷笑 憨笑 呲牙 嘿嘿 嘿哈 耶 坏笑 奸笑 调皮
		可怜 害羞 亲亲 脸红 难过 大哭 流泪 快哭了 委屈 心碎 失望 苦涩 叹气 裂开
		发呆 撇嘴 闭嘴 惊讶 惊恐 害怕 恐惧 吓 抓狂 发怒 咒骂 皱眉 疑问 机智 阴险
		捂脸 尴尬 吃瓜 让我看看 旺柴 社会社会 翻白眼 白眼 鄙视 左哼哼 右哼哼 傲慢 悠闲 无语
		哇 天啊 囧 色 困 睡 哈欠 生病 糗大了 晕 吐 衰 汗 流汗 擦汗 抠鼻 饥饿 骷髅 嘘
		鼓掌 握手 再见 合十 加油 胜利 奋斗 强 弱 差劲 抱拳 拳头 好的 不要 勾引 拥抱 爱你
		发抖 打脸 敲打 转圈 跳跳 嘴唇 爱心 玫瑰 凋谢 庆祝 礼物 烟花 爆竹 红包 發 福
		啤酒 咖啡 西瓜 饭 蛋糕 刀 菜刀 炸弹 便便 瓢虫 猪头 闪电 月亮 太阳 足球 篮球 乒乓
		Smile Grin Laugh Chuckle Joyful Yeah! CoolGuy Shy Blush Tongue Drool Smirk Smug Sly Doge
		Cry Whimper TearingUp Sob BrokenHeart Concerned LetDown Frown Puke Angry Panic Scowl Scold
		Surprise OMG Shocked Scream Awkward Sigh Grimace Drowsy Dizzy Sleep Sweats Toasted Onlooker
		NosePick Speechless Silent Shhh Slight Commando Facepalm Bah！L Bah！R Pooh-pooh
		ThumbsUp ThumbsDown NoProb MyBad Worship KeepFighting GoForIt Respect
	`
	var rules []string
	for _, label := range strings.Fields(labels) {
		rules = append(rules, "["+label+"]", "")
	}
	return strings.NewReplacer(rules...)
}()

func validLabel(s string) bool {
	return s != "" && len(s) <= 256 && utf8.ValidString(s) && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func scrub(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\u2060', '\ufeff':
			return -1
		case '\u3000', '\u00a0', '\u2002', '\u2003', '\u2009':
			return ' '
		}
		return r
	}, s)
}
func norm(s string) string {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(scrub(s), "\r\n", "\n"), "\r", "\n"), "\n")
	for i, v := range lines {
		lines[i] = strings.TrimRightFunc(v, unicode.IsSpace)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		if r >= 0xff01 && r <= 0xff5e {
			r -= 0xfee0
		}
		return unicode.ToLower(r)
	}, scrub(s))
}
func core(s string) string {
	s = strings.TrimSpace(s)
	for range 2 {
		s = clockSuffix.ReplaceAllString(s, "")
	}
	return strings.TrimFunc(fold(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}
func nearName(want, got string) bool {
	a, c := []rune(want), []rune(got)
	if len(a) < 2 || len(a) != len(c) {
		return false
	}
	changes, limit, nonASCII := 0, 1, false
	if len(a) > 5 {
		limit = 2
	}
	for i, r := range a {
		if r > 127 {
			nonASCII = true
		}
		if r != c[i] {
			changes++
		}
	}
	return nonASCII && changes <= limit
}
func (b *Bridge) selectRoute(label string) *route {
	if len(label) > 1024 || !utf8.ValidString(label) {
		return nil
	}
	parts := strings.Split(label, "\n")
	isGroup := false
	for _, line := range parts {
		match := groupTitle.FindStringSubmatch(strings.TrimSpace(line))
		if match != nil && core(match[1]) != "" {
			if groupTitle.MatchString(strings.TrimSpace(match[1])) {
				return nil
			}
			parts = []string{match[1]}
			isGroup = true
			break
		}
	}
	if !isGroup && len(parts) > 1 {
		parts = append(parts, strings.Join(parts, " "))
	}
	for i, s := range parts {
		parts[i] = core(s)
	}
	var near *route
	ambiguous := false
	for _, p := range b.routes {
		if p.group() != isGroup {
			continue
		}
		for _, part := range parts {
			if part == p.title {
				// OCR uses the first exact hit in roster order, regardless
				// of line order. selected still checks the entire title.
				return p
			} else if nearName(p.title, part) {
				if near != nil && near != p {
					ambiguous = true
				}
				near = p
			}
		}
	}
	if ambiguous {
		return nil
	}
	return near
}

// This is the previous comparison vocabulary, required for replaying
// stored decisions. Neither mode modifies identity matching in fold.
var legacyForms = func() *strings.Replacer {
	pairs := []string{
		"⓪", "0", "ﬀ", "ff", "ﬁ", "fi", "ﬂ", "fl", "ﬃ", "ffi",
		"ﬄ", "ffl", "ﬅ", "st", "ﬆ", "st", "ĳ", "ij",
	}
	for _, block := range []struct {
		start, end rune
		value      int
	}{{'①', '⑳', 1}, {'㉑', '㉟', 21}, {'㊱', '㊿', 36}} {
		for r := block.start; r <= block.end; r++ {
			pairs = append(pairs, string(r), strconv.Itoa(block.value+int(r-block.start)))
		}
	}
	// fold has already lowercased both ordinary and circled capitals.
	for r := 'ⓐ'; r <= 'ⓩ'; r++ {
		pairs = append(pairs, string(r), string('a'+(r-'ⓐ')))
	}
	return strings.NewReplacer(pairs...)
}()

type comparisonMode bool

const currentComparison comparisonMode = false

// SetLegacyComparison selects the previous OCR rules while replaying
// existing events. Each bridge has an independent setting.
func (b *Bridge) SetLegacyComparison(legacy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.comparison = comparisonMode(legacy)
}

func (m comparisonMode) text(s string) string {
	if m {
		return legacyForms.Replace(fold(s))
	}
	return ComparisonText(s)
}

func similar(left, right string, percent int, short bool) bool {
	return currentComparison.similar(left, right, percent, short)
}

func (m comparisonMode) similar(left, right string, percent int, short bool) bool {
	if left == right {
		return true
	}
	left, right = m.text(left), m.text(right)
	if left == right {
		return true
	}
	if m == currentComparison && short {
		// decide._close first squashes the evidence, then invokes similarity
		// (which squashes it again). Its one-edit exception uses the first pass.
		if closeEnough(ComparisonText(left), ComparisonText(right), percent, false) {
			return true
		}
		return utf8.RuneCountInString(left) <= 8 && utf8.RuneCountInString(right) <= 8 && closeEnough(left, right, percent, true)
	}
	return closeEnough(left, right, percent, short)
}

// Banded edit distance on Unicode characters. Avoid unbounded work on
// long mismatches. A full match is always accepted, independent of length.
func closeEnough(left, right string, percent int, short bool) bool {
	if left == right {
		return true
	}
	a, b := []rune(left), []rune(right)
	if len(a) < len(b) {
		a, b = b, a
	}
	if len(a) > 4096 {
		return false
	}
	limit := len(a) * (100 - percent) / 100
	if short && len(a) <= 8 {
		limit = 1
	}
	if len(a)-len(b) > limit || limit == 0 {
		return false
	}
	prev, row := make([]int, len(b)+1), make([]int, len(b)+1)
	for i := range prev {
		prev[i] = i
	}
	for i, x := range a {
		first, last := max(1, i+1-limit), min(len(b), i+1+limit)
		row[0] = i + 1
		if first > 1 {
			row[first-1] = limit + 1
		}
		if last < len(b) {
			row[last+1] = limit + 1
		}
		for j := first; j <= last; j++ {
			cost := 0
			if x != b[j-1] {
				cost = 1
			}
			row[j] = min(prev[j]+1, row[j-1]+1, prev[j-1]+cost)
		}
		prev, row = row, prev
	}
	return prev[len(b)] <= limit
}

func (m comparisonMode) choose(e Event) (text string, auto, retry bool) {
	o, c, n := norm(e.OCR), norm(e.Copied), norm(e.Notified)
	if e.Text != "" {
		return o, true, false
	}
	if c != "" {
		if o == "" {
			return c, false, false
		}
		if m.similar(emojiCodes.Replace(c), o, 85, true) {
			return c, true, false
		}
		if !e.Retried {
			return "", false, true
		}
	}
	if n != "" && !strings.HasSuffix(n, "…") && !strings.HasSuffix(n, "...") && !strings.HasSuffix(n, "⋯") && m.similar(emojiCodes.Replace(n), o, 85, true) {
		return n, true, false
	}
	return o, false, false
}

func cleanMessage(text string, inline, legacy bool) CleanedText {
	normalize, space, media := normalizeBody, outputSpace, isPlaceholder
	if legacy {
		normalize, space, media = norm, unicode.IsSpace, placeholder.MatchString
	}
	text = normalize(text)
	if media(text) {
		return CleanedText{Status: "unsupported"}
	}
	lines := strings.Split(text, "\n")
	quoted := ""
	for i := len(lines) - 1; i >= 0; i-- {
		fields := strings.FieldsFunc(lines[i], space)
		if len(fields) < 4 {
			continue
		}
		divider := true
		for _, s := range fields {
			if s != "-" {
				divider = false
				break
			}
		}
		if divider {
			quoted = strings.TrimFunc(strings.Join(lines[:i], "\n"), space)
			text = strings.Join(lines[i+1:], "\n")
			break
		}
	}
	body := normalize(StripEmoji(text))
	if inline && body != "" && quoted != "" {
		q := quoted
		if prefix := quoteAuthor.FindStringIndex(quoted); prefix != nil {
			q = strings.TrimSuffix(quoted[prefix[1]:], "」")
		}
		if q = normalize(StripEmoji(q)); q != "" {
			body = "上一条你说的：" + q + "\n" + body
		}
	}
	if body == "" {
		return CleanedText{Status: "empty", Quoted: quoted != ""}
	}
	return CleanedText{Status: "ok", Text: body, Quoted: quoted != ""}
}

func withoutMention(body, self string, legacy bool) (string, bool) {
	gap := "[\\p{Zs}\\t]*"
	normalize := norm
	name := regexp.QuoteMeta(self)
	if !legacy {
		// Python's case-insensitive literal match includes both dotted
		// and dotless I. This is only for the bot mention, never identity.
		name = strings.NewReplacer("I", "[iİı]", "i", "[iİı]", "ı", "[iİı]", "İ", "[iİı]").Replace(name)
		gap = `[\p{Z}\t\v\f\r\x1c-\x1f\x85]*`
		normalize = normalizeBody
	}
	re := regexp.MustCompile("(?i)" + gap + "[@＠]" + gap + name + gap)
	if !re.MatchString(body) {
		return "", false
	}
	return normalize(re.ReplaceAllString(body, " ")), true
}

func forAgent(agent, body string) string {
	if !strings.EqualFold(agent, "codex") || !strings.Contains(body, "@") {
		return body
	}
	var out strings.Builder
	for len(body) > 0 {
		i := strings.IndexFunc(body, unicode.IsSpace)
		if i < 0 {
			i = len(body)
		}
		word := body[:i]
		if strings.HasPrefix(word, "@") {
			path, _, _ := strings.Cut(word[1:], "@")
			if strings.Contains(path, "/") {
				word = word[1:]
			}
		}
		out.WriteString(word)
		body = body[i:]
		n := len(body) - len(strings.TrimLeftFunc(body, unicode.IsSpace))
		out.WriteString(body[:n])
		body = body[n:]
	}
	text := out.String()
	if words := strings.Fields(text); len(words) > 0 && strings.HasPrefix(words[len(words)-1], "@") {
		return strings.TrimRightFunc(text, unicode.IsSpace) + " "
	}
	return text
}

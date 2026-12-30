package wxbridge

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// The original terminal messages interpolate names. Only pass generated
// ordinal labels and the literal "小号" to this renderer.
func (r *GroupDiagReport) summarize() {
	r.Verdicts = map[string]string{}
	if r.Read != nil {
		r.summarizeRead()
	}
	if r.At != nil {
		r.summarizeAt()
	}
	if c := r.Card; c != nil {
		id := "没核对"
		if c.WXIDReadable != nil {
			id = *c.WXIDReadable
		}
		has := slices.Contains(c.Words, "微信号")
		status := "看数字"
		if has && id == "exact" {
			status = "通过"
		}
		r.row("资料卡", "词 "+groupWordList(c.Words)+"；微信号认字 "+id, status)
		wx := map[string]string{"exact": "✓ 微信号认得一字不差", "one-off": "✗ 微信号认错了一个字", "none": "✗ 没认出微信号", "没核对": "· 没填微信号，没核对"}
		r.Verdicts["card"] = fmt.Sprintf("结果：\n  %s 点开了资料卡，上面%s「微信号」\n  %s", groupMark(has), groupIf(has, "有", "没看到"), wx[id])
	}
	if s := r.Send; s != nil {
		real, notice := "None", "没看出来"
		if s.RealMention != nil {
			real = *s.RealMention
			switch real {
			case "真":
				notice = "真的 @（对方收到提醒）"
			case "普通":
				notice = "普通文字（对方不会收到提醒）"
			}
		}
		r.row("小号发 @", "画面上"+groupIf(s.ConfirmedOnScreen, "看到了", "没看到")+"；@ 是："+real, "记录")
		r.Verdicts["send"] = fmt.Sprintf("结果：\n  %s 小号把这句话发出去了\n  · 你说这是：%s", groupMark(s.ConfirmedOnScreen), notice)
	}
}

func groupIf(ok bool, yes, no string) string {
	if ok {
		return yes
	}
	return no
}
func groupMark(ok bool) string { return groupIf(ok, "✓", "✗") }

func (r *GroupDiagReport) row(label, detail, result string) {
	r.Rows = append(r.Rows, [3]string{label, detail, result})
}

// Only the fixed diagnostic vocabulary is formatted, never untrusted text.
func groupWordList(words []string) string {
	if len(words) == 0 {
		return "[]"
	}
	return "['" + strings.Join(words, "', '") + "']"
}

func (r *GroupDiagReport) summarizeRead() {
	d := r.Read
	lines := []string{"结果："}
	title, status := "不带人数", "不通过：分不清群和私聊"
	if d.MemberCount != nil {
		title, status = "带人数", "记录"
		if *d.MemberCount != 0 {
			title += fmt.Sprintf("（%d 人）", *d.MemberCount)
		}
		lines = append(lines, fmt.Sprintf("  ✓ 认出这是群（群里 %d 人）", *d.MemberCount))
	} else {
		lines = append(lines, "  ✗ 没认出这是群：标题里没看到人数。请把 ~/.wxbridge/diag/group-title.png 发给开发")
	}
	r.row("群标题", title, status)
	for i := 0; i < len(d.Labels); i++ {
		label := groupLabel(i)
		s := d.Labels[label]
		ratio := "None"
		if s.HeightRatio != nil {
			ratio = strconv.FormatFloat(*s.HeightRatio, 'f', -1, 64)
			if !strings.Contains(ratio, ".") {
				ratio += ".0"
			}
		}
		ok := s.Hits > 0 && s.Exact == s.Hits && s.Merged == 0
		r.row("发话人小字 "+label, fmt.Sprintf("认出 %d 次，逐字一样 %d 次，字高比 %s，连在气泡里 %d 次", s.Hits, s.Exact, ratio, s.Merged), groupIf(ok, "通过", "看数字"))
		var line string
		switch {
		case s.Hits == 0:
			line = fmt.Sprintf("  ✗ 没认出「%s」说的话：画面上没找到他的名字%s", label, groupIf(s.Merged > 0, "（名字和消息内容粘在一起了）", "（他可能没在画面上说话）"))
		case ok:
			line = fmt.Sprintf("  ✓ 认出「%s」说的话：%d 条全对", label, s.Hits)
		default:
			line = fmt.Sprintf("  ✗ 「%s」说的话认得不准：%d 条里 %d 条名字一字不差%s", label, s.Hits, s.Exact, groupIf(s.Merged > 0, "，还有名字和内容粘在一起的", ""))
		}
		lines = append(lines, line)
	}
	if v := d.DuplicateName; v != nil {
		r.row("同名冒充", fmt.Sprintf("改名以后画面上这个名字出现 %d 次", v.Hits), "记录")
		lines = append(lines, fmt.Sprintf("  · 冒充测试：改名以后画面上「同一个名字」出现了 %d 次", v.Hits))
	}
	if d.RemarkOrGroupNick != "" {
		r.row("备注和群昵称", "群里显示："+d.RemarkOrGroupNick, "记录")
	}
	r.Verdicts["read"] = strings.Join(lines, "\n")
}

func (r *GroupDiagReport) summarizeAt() {
	a := r.At
	lines := []string{"结果：", "  " + groupMark(a.FoundBubble) + " 看到了别人 @小号 的那条消息"}
	sep := "None"
	if a.FoundBubble {
		lines = append(lines, "  "+groupMark(a.Copied)+" 复制那条消息"+groupIf(a.Copied, "成功", "没成功"))
		if a.Copied {
			ok := a.CopyForm.Found
			lines = append(lines, "  "+groupMark(ok)+" 复制出来的内容里"+groupIf(ok, "有", "没找到")+"「@小号」")
		}
		sep = strings.ReplaceAll(fmt.Sprint(a.CopyForm.Separator), " ", ", ")
	}
	lines = append(lines, "  "+groupMark(a.ListRowFound)+" 微信左边列表里找到了这个群")
	red := "None"
	if a.ListRowFound {
		red = strconv.Itoa(*a.RedBadgePixels)
		lines = append(lines, "  "+groupMark(slices.Contains(a.ListWords, "有人@我"))+" 这个群那一行显示了「有人 @ 你」的提示",
			"  "+groupMark(*a.RedBadgePixels >= 12)+" 这个群那一行有红点")
	}
	r.row("@小号", "气泡"+groupIf(a.FoundBubble, "找到", "没找到")+"；原文里 @ 后面的空白码点 "+sep, "记录")
	r.row("会话列表里的群", "这一行的词 "+groupWordList(a.ListWords)+"；红角标像素 "+red+"；免打扰 "+groupIf(a.Muted != "", a.Muted, "没问"), "记录")
	r.Verdicts["at"] = strings.Join(lines, "\n")
}

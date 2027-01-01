package wxbridge

import (
	"slices"
	"strings"
	"time"
)

const noConfirmation = "没有等确认的消息（10 分钟内有效，可能已经过期）"
const cancelledConfirmation = "已取消等确认的消息"
const replacedConfirmation = "（替换了上一条等确认的）"
const privatePromptStart = "我识别到的是：\n"
const privatePromptAgent = "\n回 /确认 才发给 "
const privatePromptEnd = "，10 分钟内有效"
const groupPromptEnd = "\n回 /确认 才交给这个群的智能体，10 分钟内有效"

func groupPromptStart(group, sender string) string {
	return "群「" + group + "」里 " + sender + " 的这句话没能复制到原文，我认出来的是：\n"
}

func confirmationSent(group string) string {
	return "已交给群「" + group + "」的智能体，答复会发到群里"
}

// MatchesConfirmation checks the text format only. The caller must verify
// the supplied peer, recipient, membership and slots independently.
func MatchesConfirmation(kind, text, group, sender string) bool {
	if (group == "") != (sender == "") {
		return false
	}
	switch kind {
	case "confirm-result":
		return group == "" && (text == cancelledConfirmation || text == noConfirmation)
	case "confirm-sent":
		return group != "" && text == confirmationSent(group)
	case "confirm-prompt":
		body := strings.TrimSuffix(text, replacedConfirmation)
		if group != "" {
			rest, prefix := strings.CutPrefix(body, groupPromptStart(group, sender))
			message, suffix := strings.CutSuffix(rest, groupPromptEnd)
			return prefix && suffix && strings.TrimSpace(message) != ""
		}
		rest, prefix := strings.CutPrefix(body, privatePromptStart)
		rest, suffix := strings.CutSuffix(rest, privatePromptEnd)
		i := strings.LastIndex(rest, privatePromptAgent)
		return prefix && suffix && i > 0 && i+len(privatePromptAgent) < len(rest)
	}
	return false
}

const privateHelp = "命令：/帮助 /列表 /状态 /停 /新 <目标> /模型 <模型> [强度] /确认 /取消 /暂停 /继续 /桥 /取 <文件名> /文件\n" +
	"群的智能体：/停 <群名> 打断它、清掉排队的；/状态 <群名> 看它在干什么\n" +
	"@目标 开头发给指定目标，例如「@codex 看一下」；//clear 这类以 // 开头的原样转成 /clear\n" +
	"智能体做出来的文件放进工作区的 data/transfer/out/ 会自动发回来；/取 不带名字列出那里最近的文件"

func (p *route) targetList() string {
	return "目标：" + strings.Join(p.targets, "、") + "；当前是 " + p.current
}

func (b *Bridge) privateMessage(now, captionAt, pendingAt time.Time, p *route, r Result, body string, auto bool) Result {
	if p.pending != nil && !pendingAt.Before(p.pending.until) {
		p.pending = nil
	}
	if b.legacyMessages {
		return b.legacyPrivateMessage(now, p, r, body, auto)
	}
	var groups []string
	if strings.HasPrefix(body, "/") || strings.HasPrefix(body, "／") {
		for _, g := range b.routes {
			if g.group() && !b.holdGroups {
				groups = append(groups, g.name)
			}
		}
	}
	q := ParsePrivateMessage(body, p.targets, groups)
	if p.pending != nil && q.Kind == "message" && q.Target == "" &&
		slices.Contains([]string{"确认", "确定", "确认。", "确定。"}, q.Text) {
		q = ParsedMessage{Kind: "command", Name: "confirm"}
	}
	if b.mode == "manual" && !(q.Kind == "command" && q.Name == "resume") {
		return r.drop("paused")
	}
	switch q.Kind {
	case "unknown":
		return r.reply(p.name, "没有这个命令：/"+q.Word+"。发 /帮助 看命令；要把以 / 开头的话原样发给智能体，前面再加一个 /，例如 //clear")
	case "empty":
		p.current = q.Target
		return b.result(p, q.Target, "reply").reply(p.name, "当前目标："+p.current)
	case "command":
		var group *route
		if (q.Name == "stop" || q.Name == "status") && q.Arg != "" {
			// The parser returned a roster entry. Avoid a second case fold
			// that might choose another group under Unicode simple folding.
			for _, g := range b.routes {
				if g.group() && g.name == q.Arg {
					group = g
					break
				}
			}
			if group == nil {
				return r.drop("unknown-peer")
			}
		}
		return b.command(now, p, group, q.Name, q.Arg)
	case "message":
		if q.Target != "" {
			r = b.result(p, q.Target, "forward")
		}
		if !auto {
			return b.confirmLater(pendingAt, p, p, r, q.Text)
		}
		p.current = r.Agent
		// Only ordinary captions share the first visible time. Commands,
		// confirmations and the absolute batch limit keep the current clock.
		if p.batch != nil && !p.batch.due(now, true) {
			return b.deliver(captionAt, p, r, q.Text)
		}
		return b.deliver(now, p, r, q.Text)
	default:
		return r.drop("empty")
	}
}

func (b *Bridge) selectTarget(p *route, r Result, arg string) Result {
	if arg == "" {
		return r.reply(p.name, "用法：/新 <目标>。"+p.targetList())
	}
	target := SwitchPrivateTarget(p.targets, arg)
	if target == "" {
		return r.reply(p.name, "没有这个目标。"+p.targetList())
	}
	p.current = target
	r = b.result(p, target, "reply")
	r.Command, r.Arg = "new", arg
	return r.reply(p.name, "当前目标："+target)
}

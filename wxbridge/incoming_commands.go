package wxbridge

import (
	"slices"
	"strings"
	"time"
)

const noConfirmation = "没有等确认的消息（10 分钟内有效，可能已经过期）"

const privateHelp = "命令：/帮助 /列表 /状态 /停 /新 <目标> /模型 <模型> [强度] /确认 /取消 /暂停 /继续 /桥 /取 <文件名> /文件\n" +
	"群的智能体：/停 <群名> 打断它、清掉排队的；/状态 <群名> 看它在干什么\n" +
	"@目标 开头发给指定目标，例如「@codex 看一下」；//clear 这类以 // 开头的原样转成 /clear\n" +
	"智能体做出来的文件放进工作区的 data/transfer/out/ 会自动发回来；/取 不带名字列出那里最近的文件"

func (p *route) targetList() string {
	return "目标：" + strings.Join(p.targets, "、") + "；当前是 " + p.current
}

func (b *Bridge) privateMessage(now time.Time, p *route, r Result, body string, auto bool) Result {
	if p.pending != nil && !now.Before(p.pending.until) {
		p.pending = nil
	}
	if b.legacyMessages {
		return b.legacyPrivateMessage(now, p, r, body, auto)
	}
	var groups []string
	if strings.HasPrefix(body, "/") || strings.HasPrefix(body, "／") {
		for _, g := range b.routes {
			if g.group() {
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
			return b.confirmLater(now, p, p, r, q.Text)
		}
		p.current = r.Agent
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

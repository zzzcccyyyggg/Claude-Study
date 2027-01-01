package wxbridge

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

var commands = map[string]string{
	"帮助": "help", "help": "help", "列表": "list", "list": "list", "状态": "status", "status": "status",
	"停": "stop", "stop": "stop", "新": "new", "new": "new", "模型": "model", "model": "model",
	"确认": "confirm", "ok": "confirm", "confirm": "confirm", "取消": "cancel", "cancel": "cancel",
	"暂停": "pause", "pause": "pause", "继续": "resume", "resume": "resume", "桥": "bridge", "bridge": "bridge",
	"取": "get", "get": "get", "文件": "files", "files": "files",
}

var modelName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$")

func validModel(agent, model, effort string) bool {
	if model != "" && !modelName.MatchString(model) {
		return false
	}
	switch strings.ToLower(effort) {
	case "", "low", "medium", "high", "xhigh", "max":
		return true
	case "minimal", "ultra":
		return strings.EqualFold(agent, "codex")
	}
	return false
}

func canonical(options []string, name string) string {
	for _, s := range options {
		if strings.EqualFold(s, name) {
			return s
		}
	}
	return ""
}
func (b *Bridge) groupNamed(s string) *route {
	for _, g := range b.routes {
		if g.group() && strings.EqualFold(s, g.name) {
			return g
		}
	}
	return nil
}

func (b *Bridge) groupMessage(arrived, readAt time.Time, p *route, r Result, body string, auto bool) Result {
	body, ok := withoutMention(body, p.self, b.legacyMessages)
	if !ok {
		return r.drop("no-at")
	}
	if body == "" {
		return r.drop("empty")
	}
	who := r.Sender
	limiter := p.limits[who]
	if limiter == nil {
		limiter = &rate{}
		p.limits[who] = limiter
	}
	// The archived GroupLimit samples its clock in allow, and again
	// inside tell only if this message was rejected.
	now := b.screenTime(arrived, readAt)
	limiter.times = slices.DeleteFunc(limiter.times, func(t time.Time) bool { return now.Sub(t) >= time.Minute })
	if len(limiter.times) >= 3 {
		r = r.drop("rate")
		tellAt := b.screenTime(now, readAt)
		if tellAt.Before(limiter.toldUntil) {
			return r
		}
		limiter.toldUntil = tellAt.Add(time.Minute)
		if b.legacyMessages {
			return r.reply(p.name, who+"，请等一分钟再发。")
		}
		return r.reply(p.name, who+"：说得太快了，这条没收，过一分钟再发")
	}
	limiter.times = append(limiter.times, now)
	if strings.HasPrefix(body, "/") || strings.HasPrefix(body, "／") {
		if b.legacyMessages {
			return r.reply(p.name, who+"，管理指令仅限私聊。")
		}
		return r.reply(p.name, who+"：群里不能用命令")
	}
	body = who + "：" + body
	if !auto {
		if b.admin == nil || b.holdPrivate {
			return r.drop("group-ocr-no-admin")
		}
		return b.confirmLater(b.screenTime(now, readAt), b.admin, p, r, body)
	}
	r.Action, r.Body = "forward", forAgent(p.engine(r.Agent), body)
	return r
}

func (b *Bridge) confirmLater(now time.Time, owner, p *route, r Result, body string) Result {
	note := ""
	if owner.pending != nil && now.Before(owner.pending.until) {
		note = replacedConfirmation
		if b.legacyMessages {
			note = "（已覆盖先前的待确认内容）"
		}
	}
	owner.pending = &confirmation{peer: p, target: r.Agent, text: body, sender: r.Sender, until: now.Add(10 * time.Minute)}
	r.Reason = "pending"
	if !b.legacyMessages {
		if p.group() {
			message := strings.TrimPrefix(body, r.Sender+"：")
			return r.reply(owner.name, groupPromptStart(p.name, r.Sender)+message+groupPromptEnd+note)
		}
		return r.reply(owner.name, privatePromptStart+body+privatePromptAgent+r.Agent+privatePromptEnd+note)
	}
	return r.reply(owner.name, "核对 "+p.name+" 的识别结果"+note+"\n"+body+"\n请在 10 分钟内回复 /确认 或 /取消。")
}

// Records through revision 10 used Go simple folding and different replies.
func (b *Bridge) legacyPrivateMessage(now time.Time, p *route, r Result, body string, auto bool) Result {
	if strings.HasPrefix(body, "／") {
		body = "/" + strings.TrimPrefix(body, "／")
	}
	if strings.HasPrefix(body, "＠") {
		body = "@" + strings.TrimPrefix(body, "＠")
	}
	if p.pending != nil && slices.Contains([]string{"确认", "确定", "确认。", "确定。"}, body) {
		body = "/确认"
	}
	if strings.HasPrefix(body, "/") && !strings.HasPrefix(body, "//") {
		word := strings.TrimSpace(body[1:])
		arg := ""
		if i := strings.IndexFunc(word, unicode.IsSpace); i >= 0 {
			arg = strings.TrimSpace(word[i:])
			word = word[:i]
		}
		if !strings.ContainsAny(word, "/\\.~") {
			name := commands[strings.ToLower(word)]
			var group *route
			if arg != "" {
				switch name {
				case "new", "model", "get":
				case "stop", "status":
					group = b.groupNamed(arg)
					if group == nil {
						name = ""
					} else {
						arg = group.name
					}
				default:
					name = ""
				}
			}
			if b.mode == "manual" && name != "resume" {
				return r.drop("paused")
			}
			if name == "" {
				return r.reply(p.name, "无法识别该指令。可用 /帮助 查看用法，或用 // 转发斜杠开头的文字。")
			}
			return b.command(now, p, group, name, arg)
		}
	}
	if b.mode == "manual" {
		return r.drop("paused")
	}
	if strings.HasPrefix(body, "//") {
		body = body[1:]
	} else if strings.HasPrefix(body, "@") {
		word, rest := body[1:], ""
		if i := strings.IndexAny(word, " \t\n"); i >= 0 {
			sep := word[i]
			rest, word = word[i+1:], word[:i]
			if sep != '\n' {
				rest = strings.TrimLeft(rest, " \t")
			}
		}
		if target := canonical(p.targets, word); target != "" {
			r = b.result(p, target, "forward")
			if strings.TrimSpace(rest) == "" {
				p.current = target
				return r.reply(p.name, "已选择 "+target)
			}
			body = rest
		}
	}
	if !auto {
		return b.confirmLater(now, p, p, r, body)
	}
	p.current = r.Agent
	return b.deliver(now, p, r, body)
}

func (b *Bridge) command(now time.Time, p, group *route, name, arg string) Result {
	owner := p
	if group != nil {
		owner = group
	}
	r := b.result(owner, "", "command")
	r.Command, r.Arg, r.ReplyTo = name, arg, p.name
	switch name {
	case "help":
		if !b.legacyMessages {
			return r.reply(p.name, privateHelp+"\n"+p.targetList())
		}
		return r.reply(p.name, "/列表 /状态 /停 /新 /模型 /确认 /取消 /暂停 /继续 /桥 /取 /文件。用 @目标 选择助手。")
	case "new":
		if !b.legacyMessages {
			return b.selectTarget(p, r, arg)
		}
		target := canonical(p.targets, arg)
		if target == "" {
			return r.reply(p.name, "请选择 "+strings.Join(p.targets, "、"))
		}
		p.current = target
		r = b.result(p, target, "reply")
		r.Command, r.Arg = name, arg
		return r.reply(p.name, "已选择 "+target)
	case "confirm", "cancel":
		q := p.pending
		if q != nil && b.channelHeld(q.peer) {
			return r.drop("unavailable")
		}
		p.pending = nil
		if q == nil {
			if !b.legacyMessages {
				return r.reply(p.name, noConfirmation)
			}
			return r.reply(p.name, "当前没有有效的待确认消息。")
		}
		if name == "cancel" {
			if !b.legacyMessages {
				return r.reply(p.name, cancelledConfirmation)
			}
			return r.reply(p.name, "已撤销。")
		}
		if q.peer.group() {
			r = b.result(q.peer, q.peer.current, "forward")
			r.Sender, r.Body = q.sender, forAgent(q.peer.engine(r.Agent), q.text)
			r.ReplyTo, r.Reply = p.name, confirmationSent(q.peer.name)
			if b.legacyMessages {
				r.Reply = "已转给 " + q.peer.name + " 的助手。"
			}
			return r
		}
		p.current = q.target
		return b.deliver(now, p, b.result(p, q.target, "forward"), q.text)
	}
	// Management events must not overtake an earlier file batch.
	r.Before = b.flush(now, true, false)
	switch name {
	case "pause", "resume":
		b.mode = "manual"
		if name == "resume" {
			b.mode = "auto"
		}
		r.Mode = b.mode
		if !b.legacyMessages {
			if name == "pause" {
				return r.reply(p.name, "已暂停：微信桥只看不动，发 /继续 恢复")
			}
			if !b.blocked && !b.connectionBlocked {
				return r.reply(p.name, "已恢复，微信桥接着工作")
			}
		}
		return r.reply(p.name, "当前模式 "+r.Mode)
	case "list":
		return r.reply(p.name, "可用助手 "+strings.Join(p.targets, "、")+"，当前 "+p.current)
	case "bridge":
		return r.reply(p.name, "通信模式 "+b.mode+"，当前助手 "+p.current)
	case "model":
		if !b.legacyModel {
			return b.modelCommand(p, r)
		}
		if arg == "" {
			model := r.Model
			if model == "" {
				model = "默认"
			}
			return r.reply(p.name, strings.TrimSpace(r.Agent+" "+model+" "+r.Effort))
		}
		options := strings.Fields(strings.ToLower(arg))
		next := p.defaults[r.Agent]
		if len(options) != 1 || options[0] != "default" && options[0] != "默认" {
			if len(options) > 2 {
				return r.reply(p.name, "请指定一个模型名和可选强度。")
			}
			next = preference{model: options[0]}
			if len(options) == 2 {
				next.effort = options[1]
			}
			if !validModel(p.engine(r.Agent), next.model, next.effort) {
				return r.reply(p.name, "模型名称或强度不符合要求。")
			}
		}
		// A command flushes every contact, but only this dispatch queue
		// prevents a model change on the selected thread.
		if b.busy[r.Thread] || slices.ContainsFunc(r.Before, func(job Result) bool { return job.Thread == r.Thread }) {
			return r.reply(p.name, "当前会话仍有任务，请结束后再切换。")
		}
		p.prefs[r.Agent] = next
		r.Model, r.Effort = next.model, next.effort
		return r.reply(p.name, "已更新此会话的模型选项。")
	}
	return r
}

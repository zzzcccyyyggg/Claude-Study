package wxbridge

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ModelChoice describes one chat target's launch preferences. The
// command representation is display text only, never a process request.
type ModelChoice struct {
	Agent  string `json:"agent"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

func modelFamily(agent string) string {
	if agent == "codex" {
		return agent
	}
	return "claude"
}

func (m ModelChoice) Command() string {
	agent := modelFamily(m.Agent)
	parts := []string{agent}
	if modelName.MatchString(m.Model) {
		option := "--model"
		if agent == "codex" {
			option = "-m"
		}
		parts = append(parts, option, strings.ToLower(m.Model))
	}
	if strength := modelStrength(m.Effort); strength != "" && validModel(agent, "", strength) {
		if agent == "codex" {
			parts = append(parts, "-c", "model_reasoning_effort="+strength)
		} else {
			parts = append(parts, "--effort", strength)
		}
	}
	return strings.Join(parts, " ")
}

// CommandModel reads an already supplied display string. No shell
// features are interpreted. A long flag takes priority over a short flag.
func CommandModel(command string) string {
	fields := strings.FieldsFunc(command, modelSpace)
	for _, key := range []string{"--model", "-m"} {
		if i := slices.Index(fields, key); i >= 0 && i+1 < len(fields) {
			return fields[i+1]
		}
	}
	return ""
}

func modelSpace(r rune) bool { return unicode.IsSpace(r) || r >= 28 && r <= 31 }

// The source compares Unicode word boundaries. Go's regexp \b uses only
// ASCII; map the other word characters onto a single harmless letter,
// retaining one code point per input character for the distance limit.
var modelFault = regexp.MustCompile(`(?i)\bmodel\b[^\n]{0,120}\b(?:is not supported|isn't supported|not supported when|does not exist|doesn't exist|may not exist|not found|is not available|isn't available|do not have access|don't have access)|\b(?:model_not_found|unknown model|invalid model)\b|issue with the selected model`)

func ModelTrouble(text string) bool {
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > 600 {
		return false
	}
	key := strings.Map(func(r rune) rune {
		switch r {
		case 'İ', 'ı':
			return 'i'
		case 'ſ':
			return 's'
		case 'K':
			return 'k'
		}
		if r >= utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsNumber(r)) {
			return 'x'
		}
		return r
	}, text)
	return modelFault.MatchString(key)
}

func modelExample(agent string) string {
	if agent == "codex" {
		return "gpt-6.2-astra high"
	}
	return "opus high"
}

// Hint follows a short model error only when a model was explicitly
// selected. The error text itself is never repeated in the notice.
func (m ModelChoice) Hint(target, text string) string {
	if !ModelTrouble(text) {
		return ""
	}
	return m.HintText(target)
}

// HintText formats the fixed guidance for a selected model. This lets a
// queue reader verify the notice without storing the original error.
func (m ModelChoice) HintText(target string) string {
	if !targetName.MatchString(target) {
		return ""
	}
	cmd := m.Command()
	model := CommandModel(cmd)
	if model == "" {
		return ""
	}
	return "[" + target + "] 智能体说模型「" + model + "」用不了（名字不对，或者这个账号不能用）。现在的启动命令是 " + cmd + "。发 /模型 <模型名> [强度] 换一个，例如 /模型 " + modelExample(m.Agent) + "；或者发 /模型 默认 回到管理页面里的设置"
}

func modelUsage(agent string) (who, usage string) {
	who, levels := "Claude", "low、medium、high、xhigh、max"
	if agent == "codex" {
		who, levels = "Codex", "minimal、"+levels+"、ultra"
	}
	return who, "用法：/模型 <模型> [强度]。" + who + " 的强度可以是 " + levels + "。例如 /模型 " + modelExample(agent) + "；/模型 默认 回到管理页面里的设置"
}

// ModelFor reads one exact chat and target. An empty agent selects the
// current chat target. Reading the model does not change it.
func (b *Bridge) ModelFor(peer, agent string) (ModelChoice, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.routes {
		if p.name != peer {
			continue
		}
		if agent == "" {
			agent = p.current
		}
		if !slices.Contains(p.targets, agent) {
			break
		}
		pref := p.prefs[agent]
		return ModelChoice{p.engine(agent), pref.model, pref.effort}, true
	}
	return ModelChoice{}, false
}

// SetLegacyModel preserves earlier replies for older history records.
func (b *Bridge) SetLegacyModel(enable bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.legacyModel = enable
}

// ResetModels leaves the selected target, roster and all queues intact.
func (b *Bridge) ResetModels() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, p := range b.routes {
		p.prefs = maps.Clone(p.defaults)
	}
}

// ModelCloseFailed is applied only after an explicit simulated failure
// closing a previous session. The new preference stays recorded but the
// caller must not treat the session as having been replaced successfully.
func (r Result) ModelCloseFailed() Result {
	if !r.ModelChanged || r.Command != "model" {
		return r
	}
	r.ModelChanged = false
	r.Reply = "新命令已经记下（" + (ModelChoice{r.Agent, r.Model, r.Effort}).Command() + "），但旧会话没关掉。过一会儿再发一次 /模型。"
	return r
}

// Effort names are ASCII. Do not collapse a dotted capital I to plain i.
func modelStrength(s string) string {
	if strings.ContainsRune(s, 'İ') {
		return "invalid"
	}
	return strings.ToLower(s)
}

func (b *Bridge) modelCommand(p *route, r Result) Result {
	if !slices.Contains(p.targets, r.Agent) {
		return r.reply(p.name, "没有这个目标。")
	}
	agent := modelFamily(p.engine(r.Agent))
	who, usage := modelUsage(agent)
	fields := strings.FieldsFunc(r.Arg, modelSpace)
	if len(fields) == 0 {
		current := ModelChoice{agent, r.Model, r.Effort}
		return r.reply(p.name, "现在是："+current.Command()+"。"+usage)
	}
	next := p.defaults[r.Agent]
	reset := len(fields) == 1 && (fields[0] == "默认" || strings.ToLower(fields[0]) == "default")
	if !reset {
		if len(fields) > 2 || !modelName.MatchString(fields[0]) {
			return r.reply(p.name, "模型名只能有字母、数字、点、下划线、连字符，中间不能有空格，例如 opus、gpt-6.2-astra。"+usage)
		}
		next = preference{model: strings.ToLower(fields[0])}
		if len(fields) == 2 {
			next.effort = modelStrength(fields[1])
			if !validModel(agent, "", next.effort) {
				shown := fields[1]
				if len(shown) > 256 || inflightSensitive(shown) {
					shown = "已隐去"
				}
				return r.reply(p.name, "「"+who+"」没有「"+shown+"」这个强度。"+usage)
			}
		}
	}
	if b.busy[r.Thread] || slices.ContainsFunc(r.Before, func(job Result) bool { return job.Thread == r.Thread }) {
		return r.reply(p.name, "「"+r.Agent+"」正在处理，或还有排队的消息。先等它处理完，或发 /停，再换模型。")
	}
	p.prefs[r.Agent] = next
	r.Model, r.Effort, r.ModelChanged = next.model, next.effort, true
	cmd := (ModelChoice{agent, next.model, next.effort}).Command()
	note := "已换成 " + cmd
	if reset {
		note = "已回到管理页面里的设置：" + cmd
	} else if fields[0] != next.model {
		note += "（模型名按小写：" + next.model + "）"
	}
	return r.reply(p.name, note+"。这个会话已关掉，下一条消息按新模型和强度新开一个，之前的对话不带过去。微信桥重启后回到管理页面里保存的设置。")
}

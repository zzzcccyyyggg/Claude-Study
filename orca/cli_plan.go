package orca

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// CLIPlan is an inert, short-lived comparison value. Args includes a fixed
// symbolic argv[0]. It may contain message text and should not be logged.
type CLIPlan struct {
	Args      []string `json:"args"`
	TimeoutMS int      `json:"timeout_ms"`
}

// Only canonical output of a ModelChoice for the corresponding agent.
// The option order, spaces and case are intentionally significant.
const cliModel = `[a-z0-9][a-z0-9._-]{0,63}`

var (
	cliClaude = regexp.MustCompile(`^claude( --model ` + cliModel + `)?( --effort (low|medium|high|xhigh|max))?$`)
	cliCodex  = regexp.MustCompile(`^codex( -m ` + cliModel + `)?( -c model_reasoning_effort=(minimal|low|medium|high|xhigh|max|ultra))?$`)
)

func cliTarget(item Receipt, command string) bool {
	if !worktreeEnvironment(item.Workspace) || len(command) > 120 {
		return false
	}
	switch item.Agent {
	case "claude":
		if !cliClaude.MatchString(command) {
			return false
		}
	case "codex":
		if !cliCodex.MatchString(command) {
			return false
		}
	default:
		return false
	}
	// The roster allocates monotonically increasing thread numbers.
	// The first private contact has no suffix, the first group has -g1.
	title := "ext-" + item.Agent
	if item.Sender == title {
		return true
	}
	suffix, ok := strings.CutPrefix(item.Sender, title+"-")
	if !ok {
		return false
	}
	digits, group := strings.CutPrefix(suffix, "g")
	if len(digits) == 0 || len(digits) > 20 || digits[0] < '1' || digits[0] > '9' {
		return false
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	return err == nil && (group || n >= 2)
}

// The bridge normally supplies already adapted text. Applying the same
// Codex path-mention rule again is idempotent for a queued receipt.
func cliMessage(agent, text string) string {
	if agent != "codex" || !strings.Contains(text, "@") {
		return text
	}
	var out strings.Builder
	for text != "" {
		token := strings.TrimLeftFunc(text, unicode.IsSpace)
		out.WriteString(text[:len(text)-len(token)])
		if token == "" {
			break
		}
		n := strings.IndexFunc(token, unicode.IsSpace)
		if n < 0 {
			n = len(token)
		}
		word := token[:n]
		text = token[n:]
		if strings.HasPrefix(word, "@") {
			prefix, _, _ := strings.Cut(word[1:], "@")
			if strings.Contains(prefix, "/") {
				word = word[1:]
			} else if strings.TrimLeftFunc(text, unicode.IsSpace) == "" {
				out.WriteString(word)
				out.WriteByte(' ')
				break
			}
		}
		out.WriteString(word)
	}
	return out.String()
}

// CLIPlanFor projects a due Backend.Next transition for the default own
// target. It neither consumes that transition nor launches anything.
// Empty command means the agent default. "probe-idle" and "close" are
// explicit diagnostics, never inferred from an assistant message.
func CLIPlanFor(item Receipt, need Transition, command string) (CLIPlan, error) {
	return CLIPlanForWorktree(item, need, command, "")
}

// CLIPlanForWorktree validates the operator's selector for every operation.
// Only create includes it in argv, as a single argument.
func CLIPlanForWorktree(item Receipt, need Transition, command, selector string) (CLIPlan, error) {
	return planForTarget(item, need, command, selector, item.Agent)
}

// PlanForChat is an inert plan for the built-in, offline terminal only.
// Keep the alias in the title, but check the command against its engine.
func PlanForChat(item Receipt, need Transition, command, selector, engine string) (CLIPlan, error) {
	return planForTarget(item, need, command, selector, engine)
}

func planForTarget(item Receipt, need Transition, command, selector, engine string) (CLIPlan, error) {
	worktree, err := ResolveWorktree(item.Workspace, "", selector)
	if err != nil {
		return CLIPlan{}, err
	}
	if command == "" {
		command = engine
	}
	check := item
	if engine != item.Agent {
		if !validChatEngine(item, engine) {
			return CLIPlan{}, ErrInvalid
		}
		check.Agent, check.Sender = engine, "ext-"+engine
	}
	if !cliTarget(check, command) || need.Delay < 0 {
		return CLIPlan{}, ErrInvalid
	}
	if need.Delay > 0 {
		return CLIPlan{}, ErrNotReady
	}
	if r := need.Retry; r != "" && ((need.Next != "open" && need.Next != "send") || !validRetry(r) ||
		strings.TrimSpace(r) == "" || strings.IndexFunc(r, unicode.IsControl) >= 0) {
		return CLIPlan{}, ErrInvalid
	}
	h := need.Handle
	switch need.Next {
	case "list", "relist", "create", "open":
		if h != "" {
			return CLIPlan{}, ErrInvalid
		}
	default:
		if !terminalID.MatchString(h) {
			return CLIPlan{}, ErrInvalid
		}
	}
	args := []string{"orca", "terminal"}
	timeout := 30_000
	switch need.Next {
	case "open":
		return CLIPlan{Args: []string{}}, nil
	case "list", "relist":
		args = append(args, "list")
	case "create":
		args = append(args, "create", "--worktree", worktree, "--title", item.Sender, "--command", command)
		timeout = 60_000
	case "close":
		args = append(args, "close", "--terminal", h)
	case "before", "after", "probe":
		args = append(args, "read", "--terminal", h, "--screen")
	case "idle", "wait", "probe-idle":
		wait := 3_000
		switch need.Next {
		case "wait":
			wait = 60_000
		case "probe-idle":
			wait = 1
		}
		args = append(args, "wait", "--terminal", h, "--for", "tui-idle", "--timeout-ms", strconv.Itoa(wait))
		timeout += wait
	case "send":
		if !validText(item.Text) || strings.TrimSpace(item.Text) == "" || strings.IndexFunc(item.Text, func(r rune) bool {
			return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
		}) >= 0 {
			return CLIPlan{}, ErrInvalid
		}
		args = append(args, "send", "--terminal", h, "--text", cliMessage(engine, item.Text), "--enter", "--wait-submit", "10")
		if need.Retry != "" {
			args = append(args, "--retry-request", need.Retry)
		}
		timeout = 50_000
	default:
		return CLIPlan{}, ErrInvalid
	}
	return CLIPlan{Args: append(args, "--environment", item.Workspace, "--json"), TimeoutMS: timeout}, nil
}

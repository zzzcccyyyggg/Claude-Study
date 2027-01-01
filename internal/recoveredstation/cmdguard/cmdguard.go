package cmdguard

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var (
	ErrCompoundCommand = errors.New("compound commands are denied")
	ErrPrefixDenied    = errors.New("command prefix is not allowed")
	ErrSyntax          = errors.New("invalid command quoting")
	dynamic            = regexp.MustCompile(`(?i)(^|[^a-z0-9_-])(iex|invoke-expression|-encodedcommand|-enc)($|[^a-z0-9_-])`)
	executableName     = regexp.MustCompile(`^[a-zA-Z0-9_-]+(?:\.exe)?$`)
)

var defaults = []string{
	"git status", "git diff", "git log", "go version",
	"python --version", "node --version", "ls", "dir",
}

// policy is a local JSON object with a prefixes array of command strings.
// Each prefix is matched token-for-token, including the executable name.
func Authorize(stateDir, command string) ([]string, error) {
	argv, err := Split(command)
	if err != nil {
		return nil, err
	}
	if !executableName.MatchString(argv[0]) {
		return nil, ErrPrefixDenied
	}
	var policy struct {
		Prefixes []string `json:"prefixes"`
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "cmd-policy.json"))
	builtin := errors.Is(err, os.ErrNotExist)
	switch {
	case builtin:
		policy.Prefixes = defaults
	case err != nil:
		return nil, err
	case json.Unmarshal(raw, &policy) != nil || policy.Prefixes == nil:
		return nil, errors.New("invalid command policy")
	}
	allowed := false
	for _, entry := range policy.Prefixes {
		prefix, err := Split(entry)
		if err != nil || !executableName.MatchString(prefix[0]) {
			return nil, errors.New("invalid command policy prefix")
		}
		allowed = allowed || (len(argv) >= len(prefix) && slices.Equal(argv[:len(prefix)], prefix))
	}
	if !allowed {
		return nil, ErrPrefixDenied
	}
	if builtin {
		return builtinArgs(argv)
	}
	return argv, nil
}

func builtinArgs(argv []string) ([]string, error) {
	switch argv[0] {
	case "git":
		flags := map[string][]string{
			"status": {"--short", "-s", "--branch", "-b", "--porcelain", "--untracked-files=no"},
			"diff":   {"--stat", "--name-only", "--name-status", "--cached", "--staged"},
			"log":    {"--oneline", "--stat", "--name-only", "--no-decorate", "--max-count=10"},
		}
		for _, arg := range argv[2:] {
			shortCount := len(arg) > 1 && arg[0] == '-' && strings.Trim(arg[1:], "0123456789") == ""
			if !slices.Contains(flags[argv[1]], arg) && !(argv[1] == "log" && shortCount) {
				return nil, ErrPrefixDenied
			}
		}
		if argv[1] != "status" {
			argv = append([]string{argv[0], argv[1], "--no-ext-diff", "--no-textconv"}, argv[2:]...)
		}
	case "ls", "dir":
		for _, arg := range argv[1:] {
			if !slices.Contains([]string{"-a", "-l", "-al", "-la", "--all", "."}, arg) {
				return nil, ErrPrefixDenied
			}
		}
	default:
		if len(argv) != 2 {
			return nil, ErrPrefixDenied
		}
	}
	return argv, nil
}

// Split interprets quoting only. It performs no expansions and vetoes shell
// syntax before splitting, even when it occurs inside a quoted argument.
func Split(command string) ([]string, error) {
	if strings.ContainsAny(command, ";&|><`\n\r\x00") || strings.Contains(command, "$(") || dynamic.MatchString(command) {
		return nil, ErrCompoundCommand
	}
	var argv []string
	var token strings.Builder
	var quote rune
	var started bool
	push := func() {
		if started {
			argv = append(argv, token.String())
			token.Reset()
			started = false
		}
	}
	runes := []rune(command)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		switch {
		case quote == 0 && unicode.IsSpace(ch):
			push()
		case ch == quote:
			quote = 0
		case quote == 0 && (ch == '\'' || ch == '"'):
			quote, started = ch, true
		case ch == '\\' && quote != '\'' && i+1 < len(runes) &&
			(runes[i+1] == '"' || (quote == 0 && (runes[i+1] == '\'' || unicode.IsSpace(runes[i+1])))):
			i++
			token.WriteRune(runes[i])
			started = true
		default:
			token.WriteRune(ch)
			started = true
		}
	}
	push()
	if quote != 0 || len(argv) == 0 || argv[0] == "" {
		return nil, ErrSyntax
	}
	for _, arg := range argv {
		if dynamic.MatchString(arg) {
			return nil, ErrCompoundCommand
		}
	}
	return argv, nil
}

package orca

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var targetHomePattern = regexp.MustCompile("^/home/[a-z][a-z0-9_-]{1,15}$")

func worktreeEnvironment(ws string) bool {
	return len(ws) == 4 && ws[:3] == "ws0" && ws[3] >= '1' && ws[3] <= '8'
}

// ValidWorktree checks an explicit selector. The reference's Unicode \w
// includes letters, numeric characters and underscore, but not marks.
// This is a CLI argument, never a local filesystem path to open or clean.
func ValidWorktree(selector string) bool {
	kind, value, ok := strings.Cut(selector, ":")
	if !ok {
		return false
	}
	limit := 80
	switch kind {
	case "path":
		if !strings.HasPrefix(value, "/") {
			return false
		}
		value, limit = value[1:], 200
	case "branch", "name":
	default:
		return false
	}
	if value == "" {
		return false
	}
	for _, c := range value {
		limit--
		if limit < 0 {
			return false
		}
		switch c {
		case '_', '.', '@', '+', '-':
		case '/':
			if kind == "name" {
				return false
			}
		case ' ':
			if kind != "name" {
				return false
			}
		default:
			if !unicode.IsLetter(c) && !unicode.IsNumber(c) {
				return false
			}
		}
	}
	return true
}

// ResolveWorktree takes the contents of the optional target-home control
// file, not a filename. An empty selector means the setting was omitted.
// Use ValidWorktree when parsing an explicitly supplied (possibly empty) key.
func ResolveWorktree(workspace, targetHome, selector string) (string, error) {
	if !worktreeEnvironment(workspace) {
		return "", ErrInvalid
	}
	if selector != "" {
		if !ValidWorktree(selector) {
			return "", ErrInvalid
		}
		return selector, nil
	}
	// ASCII text mode with universal newlines, read(64).strip(). The
	// reference's text reader decodes its first 8192-byte buffer up front.
	targetHome = targetHome[:min(len(targetHome), 8192)]
	if strings.IndexFunc(targetHome, func(r rune) bool { return r > unicode.MaxASCII }) < 0 {
		buf := make([]byte, 0, 64)
		for i := 0; i < len(targetHome) && len(buf) < 64; i++ {
			c := targetHome[i]
			if c == '\r' {
				if i+1 < len(targetHome) && targetHome[i+1] == '\n' {
					i++
				}
				c = '\n'
			}
			buf = append(buf, c)
		}
		home := strings.Trim(string(buf), " \t\n\r\v\f\x1c\x1d\x1e\x1f")
		if targetHomePattern.MatchString(home) {
			return "path:" + home, nil
		}
	}
	return "path:/home/" + workspace, nil
}

// NewIsolatedBackendAt keeps the operator's choice outside all receipts.
// A blank selector uses the legacy per-workspace default.
func NewIsolatedBackendAt(selector string) (Backend, error) {
	if selector != "" && !ValidWorktree(selector) {
		return Backend{}, ErrInvalid
	}
	return Backend{isolated: true, worktree: selector}, nil
}

// NewIsolatedBackendForTargets binds one operator configuration for the
// lifetime of an isolated backend. It is never stored in the message queue.
func NewIsolatedBackendForTargets(config TargetConfig) (Backend, error) {
	if !worktreeEnvironment(config.Workspace()) {
		return Backend{}, ErrInvalid
	}
	return Backend{isolated: true, targets: &config}, nil
}

func (b *Backend) targetSelector(owner route) (string, error) {
	if b.targets == nil {
		return b.worktree, nil
	}
	if owner.Workspace != b.targets.Workspace() {
		return "", ErrConflict
	}
	selector, err := b.targets.Select(owner.Agent, owner.Sender)
	if err != nil {
		return "", err
	}
	if !ValidWorktree(selector) {
		return "", ErrInvalid
	}
	return selector, nil
}

// MatchesTarget additionally checks the identity behind a listed title.
// Do this before any physical path is learned, including on model changes.
func (b *Backend) MatchesTarget(session, workspace, agent, thread, observed string) bool {
	if b == nil {
		return false
	}
	s := b.bindings[session]
	return s != nil && s.owner == (route{Workspace: workspace, Sender: thread, Agent: agent}) &&
		b.MatchesWorktree(session, workspace, observed)
}

// MatchesWorktree is for the caller's already matched handle and title.
// A symbolic selector can resolve to a path outside the selector grammar.
// Remember that exact path on its first observation for this session.
func (b *Backend) MatchesWorktree(session, workspace, observed string) bool {
	if b == nil || !b.isolated || b.OwnedHandle(session) == "" {
		return false
	}
	s := b.bindings[session]
	if s.owner.Workspace != workspace {
		return false
	}
	selector, err := b.targetSelector(s.owner)
	if err != nil {
		return false
	}
	if selector == "" || b.targets != nil && b.targets.Source(s.owner.Agent, s.owner.Sender) == "workspace" {
		// Older CLI listings can omit the optional worktreePath field.
		return observed == "" || observed == "/home/"+workspace
	}
	if path, ok := strings.CutPrefix(selector, "path:"); ok {
		return observed == path
	}
	if s.physical != "" {
		return observed == s.physical
	}
	if observed == "" {
		return true
	}
	if !strings.HasPrefix(observed, "/") || !utf8.ValidString(observed) || strings.IndexFunc(observed, unicode.IsControl) >= 0 {
		return false
	}
	s.physical = observed
	return true
}

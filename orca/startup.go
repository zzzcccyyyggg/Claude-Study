package orca

import (
	"regexp"
	"strings"
	"time"
)

// The bridge consumes named observations only. Recognizing a setup screen
// does not produce keys, answer a prompt or grant a permission.
var (
	setupTrust   = regexp.MustCompile(`(?i)one you trust|do you trust|trust (the files in |the contents of )?this (folder|directory)`)
	setupOption  = regexp.MustCompile(`(?i)^[\s\pZ]*[❯›>]?[\s\pZ]*(\p{Nd}+\.[\s\pZ]*)?yes([^\pL\pN_]|$)`)
	setupNotice  = regexp.MustCompile(`(?i)bypass permissions mode`)
	setupConfirm = regexp.MustCompile(`(?i)^[\s\pZ]*[❯›>]?[\s\pZ]*(\p{Nd}+\.[\s\pZ]*)?yes,? i accept([^\pL\pN_]|$)`)
	setupRelease = regexp.MustCompile(`(?i)update available`)
	setupSkip    = regexp.MustCompile(`(?i)esc skip`)
)

// StartupPrompt classifies a complete setup screen in the same tail as
// ScreenLooksLikeAgent. An isolated warning or menu item is insufficient.
func StartupPrompt(lines []string) string {
	if screenTailMatches(lines, setupRelease) && screenTailMatches(lines, setupSkip) {
		return "update"
	}
	trust := screenTailMatches(lines, setupTrust)
	var notice, confirm, option bool
	for i, n := len(lines)-1, 0; i >= 0 && n < screenTail; i-- {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		line := screenLine(lines[i])
		n++
		notice = notice || setupNotice.MatchString(line)
		confirm = confirm || setupConfirm.MatchString(line)
		option = option || setupOption.MatchString(line)
	}
	switch {
	case trust && option:
		return "trust"
	case notice && confirm:
		return "warning"
	}
	return ""
}

// Own mode indexes only connected rows. A newer connected observation
// replaces an earlier one for the same handle, without creating ambiguity.
func uniqueLive(items []Terminal) []Terminal {
	if len(items) < 2 {
		return items
	}
	out := make([]Terminal, 0, len(items))
	index := make(map[string]int, len(items))
	for _, item := range items {
		if !item.Connected {
			continue
		}
		if i, ok := index[item.Handle]; ok {
			out[i] = item
			continue
		}
		index[item.Handle] = len(out)
		out = append(out, item)
	}
	return out
}

type startupWindow struct {
	fresh, refreshed bool
	until            time.Time
	prompts          int
}

const (
	startupLimit       = 90 * time.Second
	startupEvery       = 2 * time.Second
	startupPromptLimit = 3
)

func (t *Turn) observeStartup(q *Bridge, now time.Time, lines []string) (Transition, error) {
	w := &t.startup
	own := t.mode == "own"
	prompt := own && StartupPrompt(lines) != ""
	human := ScreenAsksHuman(lines)
	if w.until.IsZero() {
		if human && !prompt {
			return t.fail(q, now, "blocked", "")
		}
		young := !t.binding.created.IsZero() && now.Sub(t.binding.created) < startupLimit
		if !own || !w.fresh && !young && !prompt {
			return t.fail(q, now, "not-agent", "")
		}
		// The first observation starts a new poll window. It is not itself
		// one of the setup prompts observed inside that window.
		w.until = now.Add(startupLimit)
	} else if prompt && w.prompts < startupPromptLimit {
		w.prompts++
	} else if human || prompt {
		return t.fail(q, now, "blocked", "")
	}
	if !now.Before(w.until) {
		return t.fail(q, now, "starting", "")
	}
	t.notBefore = now.Add(startupEvery)
	v := t.next("before")
	v.Delay = int(startupEvery / time.Second)
	return v, nil
}

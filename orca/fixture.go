package orca

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// AssistantInput is one observation supplied by the caller. No model is run.
type AssistantInput struct {
	Answer  string `json:"answer,omitempty"`
	Busy    bool   `json:"busy,omitempty"`
	Blocked string `json:"blocked,omitempty"`
	Startup string `json:"startup,omitempty"`
	Wait    string `json:"wait,omitempty"`
}

// Validate can be called before claiming the queue head. Reserve enough space
// for the screen wrapper, one clipped prompt, and JSON punctuation per line.
func (s AssistantInput) Validate() error {
	if s.Startup != "" || s.Wait != "" {
		if s.Answer != "" || s.Blocked != "" || s.Busy || s.Startup != "" && s.Wait != "" {
			return ErrInvalid
		}
		switch s.Startup {
		case "", "loading", "prompt", "blocked", "shell":
		default:
			return ErrInvalid
		}
		switch s.Wait {
		case "", "timeout", "probe", "unreachable", "empty", "exited":
			return nil
		default:
			return ErrInvalid
		}
	}
	if !validText(s.Answer) || s.Blocked != "" && !blockedWord.MatchString(s.Blocked) ||
		s.Busy && s.Blocked != "" || s.Answer != "" && (s.Busy || s.Blocked != "") {
		return ErrInvalid
	}
	if len(s.Answer) > (2<<20-1024)/6 {
		encoded, _ := json.Marshal(s.Answer)
		if len(encoded)+3*strings.Count(s.Answer, "\n")+1024 > 2<<20 {
			return ErrInvalid
		}
	}
	return nil
}

// Fixture generates result envelopes for a serialized Backend event loop.
// Its zero value is ready to use. It keeps only routing labels, synthetic
// terminal IDs and status metadata. Questions and answers are never cached.
type Fixture struct {
	serial       uint64
	panes        map[string]fixturePane
	views        map[string]terminalView
	worktreePath string
}

type fixturePane struct {
	owner     route
	current   string
	remaining []string
}

// Relaunch mirrors Backend.Relaunch. A failed close leaves a live, same-title
// listing for the backend to discard. It never carries a usable screen.
func (f *Fixture) Relaunch(session string, closed bool) {
	delete(f.views, session)
	p, ok := f.panes[session]
	if !ok || p.current == "" {
		return
	}
	if !closed {
		p.remaining = append(p.remaining, p.current)
	}
	p.current = ""
	f.panes[session] = p
}

func (p fixturePane) list(worktreePath string) []cliFields {
	rows := make([]cliFields, 0, len(p.remaining)+1)
	add := func(id string) {
		row := cliFields{"handle": id, "paneTitle": p.owner.Sender, "connected": true}
		if worktreePath != "" {
			row["worktreePath"] = worktreePath
		}
		rows = append(rows, row)
	}
	for _, old := range p.remaining {
		add(old)
	}
	if p.current != "" {
		add(p.current)
	}
	return rows
}

// Use the same 40-character prompt anchor as the extractor. A tail contains
// just this turn. A long prompt and unrelated historical lines can scroll off.
func fixtureScreen(item Receipt, answer string) []string {
	sign, prompt, marker := "? for shortcuts", "❯ ", "● "
	if item.Agent == "codex" {
		sign, prompt, marker = "90% context left", "› ", "• "
	}
	if answer == "" {
		return []string{strings.TrimSpace(prompt), sign}
	}
	var lines []string
	for line := range strings.SplitSeq(item.Text, "\n") {
		if strings.TrimSpace(line) != "" {
			chars := []rune(screenFold(line))
			if len(chars) > 0 {
				lines = append(lines, prompt+string(chars[:min(40, len(chars))]), "")
			}
			break
		}
	}
	for line := range strings.SplitSeq(strings.Trim(strings.ReplaceAll(answer, "\r\n", "\n"), "\n"), "\n") {
		lines = append(lines, marker+line)
		marker = "  "
	}
	return append(lines, sign)
}

// Frame returns the observation requested by Backend.Next. The backend owns
// all time gates and retries. Call Step with the same time and request ID.
func (f *Fixture) Frame(_ time.Time, item Receipt, need Transition, spec AssistantInput) (Frame, error) {
	return f.FrameForChat(item, need, spec, item.Agent)
}

func (f *Fixture) FrameForChat(item Receipt, need Transition, spec AssistantInput, engine string) (Frame, error) {
	if spec.Validate() != nil || !label(item.ID) || !label(item.Session) || !item.route().valid() ||
		!validText(item.Text) || strings.TrimSpace(item.Text) == "" ||
		!validChatEngine(item, engine) ||
		need.Retry != "" && (!validRetry(need.Retry) || need.Next != "open" && need.Next != "send") {
		return Frame{}, ErrInvalid
	}
	if need.Delay > 0 {
		return Frame{}, ErrNotReady
	}
	pane, exists := f.panes[item.Session]
	if exists && pane.owner != item.route() {
		return Frame{}, ErrConflict
	}
	frame := Frame{Kind: need.Next, Handle: need.Handle, Retry: need.Retry}
	if spec.Startup != "" && need.Next != "open" && need.Next != "list" && need.Next != "create" && need.Next != "relist" && need.Next != "before" {
		return Frame{}, ErrNotReady
	}
	switch need.Next {
	case "open", "list", "create", "relist":
		if need.Handle != "" {
			return Frame{}, ErrInvalid
		}
	case "before", "probe", "idle", "send", "wait", "after":
		if pane.current == "" || pane.current != need.Handle {
			return Frame{}, ErrConflict
		}
	default:
		return Frame{}, ErrInvalid
	}

	// A missing handle on a successful manual create can also lead to relist.
	allocate := (need.Next == "create" || need.Next == "relist") && pane.current == ""
	if allocate {
		pane.owner = item.route()
		pane.current = fmt.Sprintf("term_fixture-%016x", f.serial+1)
	}
	result := cliFields{}
	switch need.Next {
	case "open":
		return frame, nil
	case "list", "relist":
		result["terminals"] = pane.list(f.worktreePath)
	case "create":
		result["pane"] = cliFields{"handle": pane.current}
	case "before", "probe", "after":
		if need.Next == "probe" && spec.Wait == "unreachable" {
			frame.Envelope = json.RawMessage(`{"ok":false,"error":{"code":"connection_closed"}}`)
			return frame, nil
		}
		answer := ""
		if need.Next == "after" {
			if strings.TrimSpace(spec.Answer) == "" && spec.Wait != "empty" {
				return Frame{}, ErrNotReady
			}
			answer = spec.Answer
		}
		view := item
		view.Agent = engine
		lines := fixtureScreen(view, answer)
		switch spec.Startup {
		case "loading":
			lines = []string{"Loading…"}
		case "shell":
			lines = []string{"$"}
		case "prompt":
			lines = []string{"Update available", "esc skip"}
		case "blocked":
			lines = []string{"Enter to confirm"}
		}
		result["terminal"] = cliFields{"handle": pane.current, "source": "screen", "tail": lines}
	case "idle", "wait":
		// Busy/blocked are observations after submission, not failures of
		// the pre-submit idle check. An empty observation cannot complete.
		wait := cliFields{"status": "running", "satisfied": need.Next == "idle" || strings.TrimSpace(spec.Answer) != ""}
		if need.Next == "wait" && spec.Blocked != "" {
			wait["blockedReason"] = spec.Blocked
		}
		if need.Next == "wait" {
			switch spec.Wait {
			case "empty":
				wait["satisfied"] = true
			case "exited":
				wait["status"] = "exited"
			case "timeout":
				frame.Envelope = json.RawMessage(`{"ok":false,"error":{"code":"timeout"}}`)
				return frame, nil
			case "probe", "unreachable":
				frame.Envelope = json.RawMessage(`{"ok":false,"error":{"code":"runtime_timeout"}}`)
				return frame, nil
			}
		}
		result["wait"] = wait
	case "send":
		prompt := cliFields{"stages": []string{"turn_started"}}
		if need.Retry != "" {
			prompt["requestId"] = need.Retry
		}
		result["send"] = cliFields{"accepted": true, "prompt": prompt}
	}
	body, err := json.Marshal(cliFields{"ok": true, "result": result})
	if err != nil || len(body) > 2<<20 {
		return Frame{}, ErrInvalid
	}
	frame.Envelope = body
	if allocate {
		if f.panes == nil {
			f.panes = make(map[string]fixturePane)
		}
		f.serial++
		f.panes[item.Session] = pane
	}
	return frame, nil
}

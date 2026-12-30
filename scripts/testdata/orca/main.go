// Command orca is a test-only terminal protocol peer. Build it in a new,
// private temporary directory. All worktrees, commands and screens are data.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type object map[string]any

const (
	stateDir = "orca-test-state"
	format   = "offline-orca-1"
	model    = `[a-z0-9][a-z0-9._-]{0,63}`
)

var (
	workspace = regexp.MustCompile(`^ws0[1-8]$`)
	title     = regexp.MustCompile(`^ext-(claude|codex)(?:-(g?)([1-9][0-9]{0,19}))?$`)
	claude    = regexp.MustCompile(`^claude( --model ` + model + `)?( --effort (low|medium|high|xhigh|max))?$`)
	codex     = regexp.MustCompile(`^codex( -m ` + model + `)?( -c model_reasoning_effort=(minimal|low|medium|high|xhigh|max|ultra))?$`)
	// Python's Unicode \w covers letters, numbers and underscore. These
	// selectors are opaque fixture values, never host filesystem paths.
	selector = regexp.MustCompile(`^(path:/[\p{L}\p{N}_.@+/-]{1,200}|name:[\p{L}\p{N}_.@+ -]{1,80}|branch:[\p{L}\p{N}_.@+/-]{1,80})$`)
	invalid  = errors.New("invalid offline terminal data")
)

func agent(t string) string {
	m := title.FindStringSubmatch(t)
	if m == nil {
		return ""
	}
	if m[3] != "" {
		n, err := strconv.ParseUint(m[3], 10, 64)
		if err != nil || n == 1 && m[2] == "" {
			return ""
		}
	}
	return m[1]
}

func message(s string) bool {
	return len(s) <= 1<<20 && utf8.ValidString(s) && strings.TrimSpace(s) != "" &&
		strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) < 0
}

type call struct {
	Action    string `json:"action"`
	Workspace string `json:"workspace"`
	Title     string `json:"title"`
	Count     int    `json:"count"`
	TextBytes int    `json:"text_bytes,omitempty"`
}

type request struct {
	call
	handle, retry, attachment string
	worktree, command         string
}

func validCreate(title, worktree, command string) bool {
	if !selector.MatchString(worktree) || len(command) > 120 {
		return false
	}
	switch agent(title) {
	case "claude":
		return claude.MatchString(command)
	case "codex":
		return codex.MatchString(command)
	}
	return false
}

// Parse exactly the argv subset produced by CLIPlanFor. Text is consumed
// here. Only a sanitized attachment basename can enter a tool request.
func parse(args []string) (request, error) {
	var q request
	n := len(args)
	if n < 5 || args[0] != "terminal" || args[n-3] != "--environment" || !workspace.MatchString(args[n-2]) || args[n-1] != "--json" {
		return q, invalid
	}
	q.Action, q.Workspace = args[1], args[n-2]
	a := args[2 : n-3]
	switch q.Action {
	case "list":
		if len(a) != 0 {
			return q, invalid
		}
	case "create":
		if len(a) != 6 || a[0] != "--worktree" || a[2] != "--title" || a[4] != "--command" || !validCreate(a[3], a[1], a[5]) {
			return q, invalid
		}
		q.Title, q.worktree, q.command = a[3], a[1], a[5]
	case "read", "wait", "send", "close":
		if len(a) < 2 || a[0] != "--terminal" || len(a[1]) != len("term_lab-00000000") || !strings.HasPrefix(a[1], "term_lab-") {
			return q, invalid
		}
		q.handle = a[1]
		a = a[2:]
		switch q.Action {
		case "close":
			if len(a) != 0 {
				return q, invalid
			}
		case "read":
			if len(a) != 1 || a[0] != "--screen" {
				return q, invalid
			}
		case "wait":
			if len(a) != 4 || a[0] != "--for" || a[1] != "tui-idle" || a[2] != "--timeout-ms" || (a[3] != "1" && a[3] != "3000" && a[3] != "60000") {
				return q, invalid
			}
		case "send":
			if len(a) == 7 {
				if a[5] != "--retry-request" || !message(a[6]) || utf8.RuneCountInString(a[6]) > 200 || strings.IndexFunc(a[6], unicode.IsControl) >= 0 {
					return q, invalid
				}
				q.retry, a = a[6], a[:5]
			}
			if len(a) != 5 || a[0] != "--text" || !message(a[1]) || a[2] != "--enter" || a[3] != "--wait-submit" || a[4] != "10" {
				return q, invalid
			}
			q.TextBytes = len(a[1])
			q.attachment = attachmentName(a[1])
		}
	default:
		return q, invalid
	}
	return q, nil
}

type pane struct {
	Workspace string `json:"workspace"`
	Title     string `json:"title"`
	Selector  string `json:"selector,omitempty"`
	Command   string `json:"command,omitempty"`
	Handle    string `json:"handle"`
	Count     int    `json:"count"`
	Pending   bool   `json:"pending"`
	Closed    bool   `json:"closed,omitempty"`
	Archive   bool   `json:"archive,omitempty"`
}

// The CLI lists physical locations, not the name: or branch: input.
func (p pane) worktreePath() string {
	if p.Selector == "" {
		return "/home/" + p.Workspace // State saved by the original test peer.
	}
	if path, ok := strings.CutPrefix(p.Selector, "path:"); ok {
		return path
	}
	return "/home/" + p.Workspace + "/fixture-checkout"
}

type state struct {
	Format string `json:"format"`
	Panes  []pane `json:"panes"`
}

func handle(index int) string { return fmt.Sprintf("term_lab-%08d", index+1) }

// Resolve only fixed basenames under the peer's dedicated directory.
func read(root *os.Root, name string, limit int64) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, invalid
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(current, info) {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit || !utf8.Valid(data) {
		return nil, invalid
	}
	return data, nil
}

func save(root *os.Root, name string, body []byte) error {
	// Never truncate a pre-existing file, including a link to another file.
	tmp := name + ".new"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(body)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, name)
}

// A result must name this exact send, even when the pane was reused.
// Only the synthetic terminal handle determines the result filename.
func (p *pane) screen(root *os.Root) ([]string, string, error) {
	sign, prompt, bullet := "? for shortcuts", "❯", "● "
	if agent(p.Title) == "codex" {
		sign, prompt, bullet = "90% context left", "›", "• "
	}
	if !p.Pending {
		return []string{prompt, sign}, "", nil
	}
	text := fmt.Sprintf("离线助手已收到第 %d 条消息。", p.Count)
	name := "result-" + p.Handle + ".json"
	b, err := read(root, name, 128<<10)
	if errors.Is(err, os.ErrNotExist) {
		if p.Archive {
			return []string{prompt, sign}, "", nil
		}
		name = ""
	} else {
		var input struct {
			Count int    `json:"count"`
			Text  string `json:"text"`
		}
		d := json.NewDecoder(bytes.NewReader(b))
		d.DisallowUnknownFields()
		if err != nil || d.Decode(&input) != nil || d.Decode(new(any)) != io.EOF || input.Count != p.Count || !message(input.Text) {
			return nil, "", invalid
		}
		text = input.Text
		if p.Archive {
			text = archiveReply(text)
			if text == "" {
				return nil, "", invalid
			}
		}
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := range lines {
		lines[i] = bullet + lines[i]
		bullet = "  "
	}
	p.Pending, p.Archive = false, false
	return append(lines, sign), name, nil
}

func (s *state) dispatch(root *os.Root, q *request) (object, string, error) {
	result := object{}
	consumed := ""
	switch q.Action {
	case "list":
		items := []object{}
		for _, p := range s.Panes {
			if !p.Closed && p.Workspace == q.Workspace {
				items = append(items, object{"handle": p.Handle, "paneTitle": p.Title, "connected": true, "worktreePath": p.worktreePath()})
			}
		}
		result["terminals"] = items
		q.Count = len(items)
	case "create":
		if len(s.Panes) >= 256 {
			return nil, "", invalid
		}
		p := pane{Workspace: q.Workspace, Title: q.Title, Handle: handle(len(s.Panes)),
			Selector: q.worktree, Command: q.command}
		s.Panes = append(s.Panes, p)
		result["pane"] = object{"handle": p.Handle}
	default:
		for i := range s.Panes {
			p := &s.Panes[i]
			if p.Closed || p.Workspace != q.Workspace || p.Handle != q.handle {
				continue
			}
			q.Title, q.Count = p.Title, p.Count
			switch q.Action {
			case "close":
				p.Closed, p.Pending, p.Archive = true, false, false
			case "wait":
				result["wait"] = object{"status": "running", "satisfied": !p.Archive || p.resultReady(root)}
			case "send":
				if p.Pending || p.Count >= 1<<20 {
					return failure("busy"), "", nil
				}
				p.Count++
				p.Pending = true
				if err := p.requestArchive(root, q.attachment); err != nil {
					return nil, "", err
				}
				prompt := object{"stages": []string{"turn_started"}}
				if q.retry != "" {
					prompt["requestId"] = q.retry
				}
				result["send"] = object{"accepted": true, "prompt": prompt}
			case "read":
				lines, file, err := p.screen(root)
				if err != nil {
					return nil, "", err
				}
				consumed = file
				result["terminal"] = object{"handle": p.Handle, "source": "screen", "tail": lines}
			}
			q.Count = p.Count
			return object{"ok": true, "result": result}, consumed, nil
		}
		return failure("terminal_not_found"), "", nil
	}
	return object{"ok": true, "result": result}, "", nil
}

func failure(code string) object { return object{"ok": false, "error": object{"code": code}} }

func run(dir string, args []string) (object, error) {
	q, err := parse(args)
	if err != nil {
		return nil, err
	}
	parent, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	err = parent.Mkdir(stateDir, 0700)
	fresh := err == nil
	if !fresh && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := parent.Lstat(stateDir)
	if err != nil || !info.IsDir() {
		return nil, invalid
	}
	root, err := parent.OpenRoot(stateDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for i := 0; ; i++ {
		lock, e := root.OpenFile(".active", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e == nil {
			lock.Close()
			break
		}
		if !errors.Is(e, os.ErrExist) || i >= 100 {
			return nil, invalid
		}
		time.Sleep(5 * time.Millisecond)
	}
	defer root.Remove(".active")

	var s state
	var trace []byte
	if fresh {
		s = state{Format: format, Panes: []pane{}}
	} else {
		body, err := read(root, "state.json", 128<<10)
		if err != nil || json.Unmarshal(body, &s) != nil || s.Format != format || s.Panes == nil || len(s.Panes) > 256 {
			return nil, invalid
		}
		for i, p := range s.Panes {
			if p.Handle != handle(i) || !workspace.MatchString(p.Workspace) || agent(p.Title) == "" ||
				(p.Selector != "" || p.Command != "") && !validCreate(p.Title, p.Selector, p.Command) ||
				p.Count < 0 || p.Count > 1<<20 || p.Pending && (p.Closed || p.Count == 0) ||
				p.Archive && (!p.Pending || p.Count != 2) {
				return nil, invalid
			}
		}
		trace, err = read(root, "trace.jsonl", 2<<20)
		if err != nil {
			return nil, err
		}
	}
	reply, consumed, err := s.dispatch(root, &q)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	entry, err := json.Marshal(q.call)
	if err != nil {
		return nil, err
	}
	if len(body) > 128<<10 || len(trace)+len(entry)+1 > 2<<20 {
		return nil, invalid
	}
	if err = save(root, "state.json", body); err != nil {
		return nil, err
	}
	if err = save(root, "trace.jsonl", append(append(trace, entry...), '\n')); err != nil {
		return nil, err
	}
	if consumed != "" {
		if err = root.Remove(consumed); err != nil {
			return nil, err
		}
	}
	return reply, nil
}

func main() {
	exe, err := os.Executable()
	var out object
	if err == nil {
		out, err = run(filepath.Dir(exe), os.Args[1:])
	}
	if err != nil {
		out = failure("bad_output")
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}

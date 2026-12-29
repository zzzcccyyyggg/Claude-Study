package orca

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// The communication side consumes CLI result envelopes, not terminal
// transcripts concatenated across redraws. No subprocess is required.
type Terminal struct {
	Handle, Title, Worktree string
	Connected               bool
}
type Outcome struct {
	Why, Retry, Blocked, Handle, RequestID string
	Terminals                              []Terminal
	Idle, Exited, Started                  bool
	Lines                                  []string
}

var terminalID = regexp.MustCompile("^term_[A-Za-z0-9-]{1,80}$")
var blockedWord = regexp.MustCompile("^[a-z][a-z0-9_-]{0,63}$")

func failureKind(code string) string {
	code = strings.ToLower(code)
	switch code {
	case "terminal_not_found", "terminal_exited", "not_found", "terminal_unavailable":
		return "no-terminal"
	case "", "cli_missing", "bad_output", "connection_closed", "pairing_failed":
		return "unreachable"
	}
	if strings.Contains(code, "unavailable") || strings.Contains(code, "timeout") {
		return "unreachable"
	}
	return "rejected"
}

// Preserve object order. A create response sometimes wraps the handle
// in a nested result, while a sibling entry may name another terminal.
func nestedHandle(raw []byte, depth int) string {
	if depth < 0 {
		return ""
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	head, e := d.Token()
	if e != nil || head != json.Delim('{') {
		return ""
	}
	first := ""
	for d.More() {
		key, e := d.Token()
		if e != nil {
			return ""
		}
		var child json.RawMessage
		if d.Decode(&child) != nil {
			return ""
		}
		var candidate string
		if key == "handle" && json.Unmarshal(child, &candidate) == nil && terminalID.MatchString(candidate) {
			return candidate
		}
		if first == "" {
			first = nestedHandle(child, depth-1)
		}
	}
	return first
}

// Retry IDs from transport errors have a character limit. Likewise the
// caller has its own binding policy, which is not a transport parsing rule.
func retryLabel(id string) string {
	if !utf8.ValidString(id) || utf8.RuneCountInString(id) > 200 {
		return ""
	}
	return id
}

// Map keys are case-sensitive. Decode only the chosen envelope branch,
// ignoring malformed fields that belong to some other operation.
type cliFields map[string]any

func (m cliFields) object(name string) cliFields {
	child, _ := m[name].(map[string]any)
	return child
}
func (m cliFields) text(name string) string {
	value, _ := m[name].(string)
	return value
}

// The reference checks truthiness for ok/accepted, but compares satisfied
// and connected to the actual boolean singletons.
func cliTruthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	case []any:
		return len(x) != 0
	case map[string]any:
		return len(x) != 0
	}
	return false
}

func cliStarted(v any) bool {
	const marker = "turn_started"
	switch stages := v.(type) {
	case []any:
		for _, stage := range stages {
			if stage == marker {
				return true
			}
		}
	case string:
		return strings.Contains(stages, marker)
	case map[string]any:
		_, ok := stages[marker]
		return ok
	}
	return false
}

func cliSend(send cliFields) Outcome {
	if !cliTruthy(send["accepted"]) {
		return Outcome{Why: "rejected"}
	}
	p := send.object("prompt")
	// A prompt observation supplies its original request ID verbatim,
	// unlike the bounded orchestrationRequestId on a transport error.
	v := Outcome{RequestID: p.text("requestId")}
	observation, provider := p.text("observation"), p.text("provider")
	switch {
	case observation == "permission":
		v.Why, v.Retry = "blocked", v.RequestID
	case observation == "incarnation_replaced":
		v.Why = "no-terminal"
	case cliStarted(p["stages"]):
		v.Started = true
	case provider == "old-host" || provider == "unsupported" || observation == "unsupported":
	default:
		v.Why, v.Retry = "busy", v.RequestID
	}
	return v
}

func cliRead(terminal cliFields) Outcome {
	// Even an unusable screen can identify its pane. A stale exit event
	// must never invalidate a different pane currently bound to this turn.
	v := Outcome{Handle: terminal.text("handle")}
	if terminal.text("status") == "exited" {
		v.Why = "no-terminal"
		return v
	}
	if source := terminal["source"]; source != nil && source != "screen" {
		v.Why = "unreachable"
		return v
	}
	switch tail := terminal["tail"].(type) {
	case []any:
		for _, line := range tail {
			text, _ := line.(string)
			v.Lines = append(v.Lines, text)
		}
	case string:
		// A scalar string was iterated by Unicode code point.
		for _, r := range tail {
			v.Lines = append(v.Lines, string(r))
		}
	}
	return v
}

func cliList(items []any) Outcome {
	var v Outcome
	for _, item := range items {
		fields, _ := item.(map[string]any)
		handle, ok := fields["handle"].(string)
		if !ok {
			continue
		}
		// Listing projects strings as received. The backend checks the
		// stricter terminalID syntax when choosing and binding a handle.
		row := cliFields(fields)
		title := row.text("paneTitle")
		if title == "" {
			title = row.text("title")
		}
		v.Terminals = append(v.Terminals, Terminal{Handle: handle, Title: title, Worktree: row.text("worktreePath"), Connected: row["connected"] != false})
	}
	return v
}

// DecodeEnvelope maps only the fields used by the dispatcher. The error
// message may contain private text and is never returned to the caller.
func DecodeEnvelope(kind string, raw []byte) Outcome {
	bad := Outcome{Why: "unreachable"}
	var env map[string]json.RawMessage
	if len(raw) > 2<<20 || json.Unmarshal(raw, &env) != nil {
		return bad
	}
	var ok any
	if json.Unmarshal(env["ok"], &ok) != nil {
		return bad
	}
	if !cliTruthy(ok) {
		var detail cliFields
		if data := env["error"]; len(data) != 0 && json.Unmarshal(data, &detail) != nil {
			return bad
		}
		code := detail.text("code")
		if kind == "wait" && (strings.EqualFold(code, "timeout") || strings.EqualFold(strings.TrimSpace(detail.text("message")), "timeout")) {
			return Outcome{}
		}
		v := Outcome{Why: failureKind(code)}
		if kind == "create" && v.Why != "unreachable" {
			v.Why = "rejected"
		}
		if kind == "send" {
			v.Retry = retryLabel(detail.object("data").text("orchestrationRequestId"))
		}
		return v
	}
	if kind == "create" {
		return Outcome{Handle: nestedHandle(env["result"], 3)}
	}
	var result cliFields
	if data := env["result"]; len(data) != 0 && json.Unmarshal(data, &result) != nil {
		return bad
	}
	switch kind {
	case "list":
		entries, _ := result["terminals"].([]any)
		return cliList(entries)
	case "read":
		return cliRead(result.object("terminal"))
	case "wait":
		w := result.object("wait")
		v := Outcome{Idle: w["satisfied"] == true, Exited: w.text("status") == "exited"}
		if reason := w.text("blockedReason"); !v.Idle && blockedWord.MatchString(reason) {
			v.Blocked = reason
		}
		return v
	case "send":
		return cliSend(result.object("send"))
	default:
		return Outcome{Why: "rejected"}
	}
}

package wxbridge

import "strings"

// ParsedMessage describes a private chat line before any action is taken.
// Kind is command, unknown, empty (a target only), or message. An empty
// Target on a message leaves the current destination unchanged.
type ParsedMessage struct {
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	Arg    string `json:"arg,omitempty"`
	Word   string `json:"word,omitempty"`
	Target string `json:"target,omitempty"`
	Text   string `json:"text,omitempty"`
}

// Command spelling uses the same Unicode lowercase and whitespace rules
// as output names. A wider OCR match here could select a different target.
func privateMatch(names []string, value string) string {
	key := outputLower(value)
	for _, name := range names {
		if outputLower(name) == key {
			return name
		}
	}
	return ""
}

// SwitchPrivateTarget resolves a /new argument within the caller's current
// target list. The caller decides whether to commit this selection.
func SwitchPrivateTarget(targets []string, arg string) string {
	return privateMatch(targets, strings.TrimFunc(arg, outputSpace))
}

// ParsePrivateMessage classifies already selected private text. The caller
// supplies only permitted targets and groups and retains control of pending
// confirmations, pause state and command authorization.
func ParsePrivateMessage(text string, targets, groups []string) ParsedMessage {
	text = strings.TrimFunc(text, outputSpace)
	switch {
	case strings.HasPrefix(text, "／"):
		text = "/" + text[len("／"):]
	case strings.HasPrefix(text, "＠"):
		text = "@" + text[len("＠"):]
	}
	plain := ParsedMessage{Kind: "message", Text: text}
	switch {
	case strings.HasPrefix(text, "//"):
		plain.Text = text[1:]
	case strings.HasPrefix(text, "/"):
		word, arg := strings.TrimLeftFunc(text[1:], outputSpace), ""
		if i := strings.IndexFunc(word, outputSpace); i >= 0 {
			word, arg = word[:i], strings.TrimLeftFunc(word[i:], outputSpace)
		}
		if strings.ContainsAny(word, "/\\.~") {
			return plain
		}
		name := commands[outputLower(word)]
		if arg != "" {
			switch name {
			case "new", "model", "get":
			case "stop", "status":
				arg = privateMatch(groups, arg)
				if arg == "" {
					name = ""
				}
			default:
				name = ""
			}
		}
		if name == "" {
			runes := []rune(word)
			return ParsedMessage{Kind: "unknown", Word: string(runes[:min(20, len(runes))])}
		}
		return ParsedMessage{Kind: "command", Name: name, Arg: arg}
	case strings.HasPrefix(text, "@"):
		// Only ASCII horizontal spacing or one newline separates the
		// target. Indentation following a newline belongs to the body.
		word, body := text[1:], ""
		if i := strings.IndexAny(word, " \t\n"); i >= 0 {
			body = word[i+1:]
			if word[i] != '\n' {
				body = strings.TrimLeft(body, " \t")
			}
			word = word[:i]
		}
		if word == "" || strings.ContainsRune(word, '@') || strings.IndexFunc(word, outputSpace) >= 0 {
			return plain
		}
		// The mention lookup is built in declaration order, with the
		// last spelling retained for a repeated key.
		key := outputLower(word)
		for i := len(targets) - 1; i >= 0; i-- {
			if outputLower(targets[i]) != key {
				continue
			}
			if body == "" {
				return ParsedMessage{Kind: "empty", Target: targets[i]}
			}
			return ParsedMessage{Kind: "message", Target: targets[i], Text: body}
		}
	}
	return plain
}

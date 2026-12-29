package workspace

import (
	"slices"
	"strconv"
)

// Command describes parsed argument tokens only. A successful parse does
// not authorize an action or look up the referenced workspace.
type Command struct {
	Name      string `json:"name"`
	ID        string `json:"id,omitempty"`
	Option    string `json:"option,omitempty"`
	Port      int    `json:"port,omitempty"`
	Component string `json:"component,omitempty"`
}

// UsageError contains fixed diagnostics only. No user-supplied argument is
// included in an error. errors.Is(err, ErrInvalid) is also supported.
type UsageError struct {
	Code    int    `json:"code"`
	Step    string `json:"step"`
	Message string `json:"message"`
}

func (e *UsageError) Error() string { return e.Message }
func (e *UsageError) Unwrap() error { return ErrInvalid }

func commandError(message string) (Command, error) {
	return Command{}, &UsageError{Code: 2, Step: "参数校验", Message: message}
}
func commandID(id string) bool {
	return len(id) == 4 && id[:3] == "ws0" && id[3] >= '1' && id[3] <= '8'
}
func commandPort(s string) (int, bool) {
	if len(s) != 4 {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	// The active port group is a runtime property. Syntax permits all four.
	return n, err == nil && n >= 6768 && n <= 9775 && n%1000 >= 768 && n%1000 <= 775
}
func oneOfCommandWords(token string, words ...string) bool { return slices.Contains(words, token) }

// ParseCommand parses an argv vector beginning with the subcommand. It
// never tokenizes a shell line, reads stdin or executes a handler.
func ParseCommand(argv []string) (Command, error) {
	if len(argv) == 0 {
		return commandError("缺少子命令")
	}
	cmd := Command{Name: argv[0]}
	a := argv[1:]
	switch cmd.Name {
	case "host-status", "allocate", "host-packages", "comm-packages", "fw-compat", "files-list", "port-group", "open-ports-list":
		if len(a) != 0 {
			return commandError("该子命令不接受参数")
		}
		return cmd, nil
	case "provision", "setup", "start", "stop", "status", "link", "pair-offer", "rdp-password", "wxbridge-status",
		"set-egress", "clear-egress", "test-egress", "set-identity", "clear-identity", "set-resources", "set-contacts",
		"set-sshkey", "clear-sshkey", "files-info", "repair-agents", "set-open-ports":
		if len(a) != 1 {
			return commandError("该子命令只接受一个编号")
		}
		cmd.ID = a[0]
	case "destroy":
		if len(a) != 2 || !oneOfCommandWords(a[1], "--keep-home", "--delete-home") {
			return commandError("destroy 需要编号和 --keep-home 或 --delete-home 之一")
		}
		cmd.ID, cmd.Option = a[0], a[1]
	case "set-port":
		if len(a) != 2 {
			return commandError("set-port 需要编号和端口")
		}
		cmd.ID = a[0]
	case "set-component":
		if len(a) != 3 || !oneOfCommandWords(a[1], "desktop", "rdp", "files", "wxbridge") || !oneOfCommandWords(a[2], "on", "off") {
			return commandError("set-component 需要编号、desktop|rdp|files|wxbridge 之一、on|off 之一")
		}
		cmd.ID, cmd.Component, cmd.Option = a[0], a[1], a[2]
	case "wxbridge-mode":
		if len(a) != 2 || !oneOfCommandWords(a[1], "manual", "auto") {
			return commandError("wxbridge-mode 需要编号和 manual|auto 之一")
		}
		cmd.ID, cmd.Option = a[0], a[1]
	case "orca-runtime":
		if len(a) != 1 || !oneOfCommandWords(a[0], "status", "update", "run", "restart-stale") {
			return commandError("orca-runtime 需要 status|update|run|restart-stale 之一")
		}
		cmd.Option = a[0]
		return cmd, nil
	case "host-clean":
		if len(a) != 1 || !oneOfCommandWords(a[0], "scan", "run", "auto") {
			return commandError("host-clean 需要 scan|run|auto 之一")
		}
		cmd.Option = a[0]
		return cmd, nil
	case "mihomo":
		switch {
		case len(a) == 1 && oneOfCommandWords(a[0], "list", "add", "update", "refresh", "remove", "default", "test", "reconcile"):
			cmd.Option = a[0]
			return cmd, nil
		case len(a) == 2 && oneOfCommandWords(a[0], "verify", "ready"):
			cmd.Option, cmd.ID = a[0], a[1]
		default:
			return commandError("mihomo 需要 list|add|update|refresh|remove|default|test 之一")
		}
	case "agent":
		if len(a) != 3 || !(a[1] == "check" && a[2] == "all" ||
			oneOfCommandWords(a[1], "install", "update", "uninstall") && oneOfCommandWords(a[2], "codex", "claude", "grok", "antigravity")) {
			return commandError("agent 需要编号、install|update|uninstall 之一和 codex|claude|grok|antigravity 之一，或者 check all")
		}
		cmd.ID, cmd.Option, cmd.Component = a[0], a[1], a[2]
	case "orcalink":
		if len(a) != 2 || !oneOfCommandWords(a[0], "add", "remove", "pair") {
			return commandError("orcalink 需要 add|remove|pair 之一和一个通讯区编号")
		}
		cmd.Option, cmd.ID = a[0], a[1]
	case "filelink":
		if len(a) != 2 || !oneOfCommandWords(a[0], "add", "remove", "key") {
			return commandError("filelink 需要 add|remove|key 之一和一个通讯区编号")
		}
		cmd.Option, cmd.ID = a[0], a[1]
	case "compute":
		if len(a) != 2 || !oneOfCommandWords(a[0], "pair-file", "set", "remove", "revoke-pair", "status", "register-key", "renew", "stations") {
			return commandError("compute 需要 pair-file|set|remove|revoke-pair|status|register-key|renew|stations 之一和一个工作区编号")
		}
		cmd.Option, cmd.ID = a[0], a[1]
	default:
		return commandError("未知子命令")
	}

	// Shape and fixed option checks precede ID validation. A bad ID in
	// set-port also takes precedence over a malformed port.
	if !commandID(cmd.ID) {
		return commandError("编号必须是 ws01 到 ws08")
	}
	if cmd.Name == "set-port" {
		port, ok := commandPort(a[1])
		if !ok {
			return commandError("端口不对：只能是 6768 到 6775，换了端口组的是 7768 到 7775 这样的")
		}
		cmd.Port = port
	}
	return cmd, nil
}

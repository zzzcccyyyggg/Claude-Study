package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"wscompute/workspace"
)

// Plan is the explicit offline boundary for the original workspace-ctl
// command set. It describes the parsed command without touching host state.
type Plan struct {
	Action            string            `json:"action"`
	OK                bool              `json:"ok"`
	Mode              string            `json:"mode"`
	Command           workspace.Command `json:"command"`
	Execution         string            `json:"execution"`
	RequiresRoot      bool              `json:"requiresRoot"`
	HostEffects       string            `json:"hostEffects"`
	RequiresHostState bool              `json:"requiresHostState"`
}

type Failure struct {
	Action  string `json:"action"`
	OK      bool   `json:"ok"`
	Code    int    `json:"code"`
	Step    string `json:"step"`
	Message string `json:"message"`
}

func writeJSON(w io.Writer, value any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(value)
}

func fail(w io.Writer, code int, step, message string) int {
	if err := writeJSON(w, Failure{Action: "workspace-ctl", OK: false, Code: code, Step: step, Message: message}); err != nil {
		return 1
	}
	return code
}

// run accepts only the explicit --offline mode. The real workspace-ctl is a
// privileged root/systemd program and is deliberately not emulated here.
func run(argv []string, out io.Writer) int {
	if len(argv) == 0 || argv[0] != "--offline" {
		return fail(out, 2, "入口边界", "此构建只提供 --offline 计划模式，真实主机操作需要原始特权入口")
	}
	cmd, err := workspace.ParseCommand(argv[1:])
	if err != nil {
		var usage *workspace.UsageError
		if errors.As(err, &usage) {
			return fail(out, usage.Code, usage.Step, usage.Message)
		}
		return fail(out, 2, "参数校验", "工作区命令无法解析")
	}
	plan := Plan{
		Action:            "workspace-ctl",
		OK:                true,
		Mode:              "offline-plan",
		Command:           cmd,
		Execution:         "not-executed",
		RequiresRoot:      true,
		HostEffects:       "none",
		RequiresHostState: true,
	}
	if err := writeJSON(out, plan); err != nil {
		return 1
	}
	return 0
}

func main() {
	if code := run(os.Args[1:], os.Stdout); code != 0 {
		os.Exit(code)
	}
}

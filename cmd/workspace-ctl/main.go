package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"wscompute/internal/hostinstall"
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

// Observation is the read-only host status entry. Root is intentionally not
// echoed because it can contain a username or another local path. The report
// contains only normalized observations and fixed diagnostics.
type Observation struct {
	Action string                     `json:"action"`
	OK     bool                       `json:"ok"`
	Mode   string                     `json:"mode"`
	Report workspace.HostStatusReport `json:"report"`
}

// TargetPlan is the explicit host-root planning boundary. It carries the
// fixed execution plan while making it clear that no host action occurred.
// The target is echoed because this is an explicit local operator request.
type TargetPlan struct {
	Action       string                        `json:"action"`
	OK           bool                          `json:"ok"`
	Mode         string                        `json:"mode"`
	Target       string                        `json:"target"`
	Command      workspace.Command             `json:"command"`
	Execution    string                        `json:"execution"`
	HostEffects  string                        `json:"hostEffects"`
	RequiresRoot bool                          `json:"requiresRoot"`
	Plan         hostinstall.HostExecutionPlan `json:"plan"`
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

func runTargetPlan(target string, commandArgs []string, out io.Writer) int {
	if len(commandArgs) > 0 && commandArgs[0] == "--" {
		commandArgs = commandArgs[1:]
	}
	if len(commandArgs) == 0 {
		return fail(out, 2, "目标根计划", "目标根计划需要工作区子命令")
	}
	cmd, err := workspace.ParseCommand(commandArgs)
	if err != nil {
		var usage *workspace.UsageError
		if errors.As(err, &usage) {
			return fail(out, usage.Code, usage.Step, usage.Message)
		}
		return fail(out, 2, "参数校验", "工作区命令无法解析")
	}
	plan, err := hostinstall.BuildExecutionPlan(target, cmd)
	if err != nil {
		return fail(out, 2, "目标根计划", "目标根目录或主机命令无效")
	}
	if err := writeJSON(out, TargetPlan{
		Action:       "workspace-ctl",
		OK:           true,
		Mode:         "offline-target-plan",
		Target:       plan.Target,
		Command:      cmd,
		Execution:    "not-executed",
		HostEffects:  "none",
		RequiresRoot: plan.RequiresRoot,
		Plan:         plan,
	}); err != nil {
		return 1
	}
	return 0
}

// run accepts only the explicit --offline mode. The real workspace-ctl is a
// privileged root/systemd program and is deliberately not emulated here.
func run(argv []string, out io.Writer) int {
	if len(argv) > 0 && argv[0] == "--plan-target" {
		if len(argv) < 2 {
			return fail(out, 2, "目标根计划", "--plan-target 需要绝对目录和工作区子命令")
		}
		return runTargetPlan(argv[1], argv[2:], out)
	}
	if len(argv) > 0 && argv[0] == "--target-root" {
		if len(argv) < 3 || argv[2] != "--plan" {
			return fail(out, 2, "目标根计划", "--target-root 需要绝对目录、--plan 和工作区子命令")
		}
		return runTargetPlan(argv[1], argv[3:], out)
	}
	if len(argv) > 0 && argv[0] == "--observe" {
		if len(argv) != 2 {
			return fail(out, 2, "观察主机", "--observe 需要一个绝对目录")
		}
		snapshot, err := workspace.ObserveHostStatus(argv[1])
		if err != nil {
			return fail(out, 2, "观察主机", "无法读取指定的主机根目录")
		}
		report, err := workspace.SummarizeHostStatus(snapshot, nil)
		if err != nil {
			return fail(out, 2, "观察主机", "主机观察结果无法汇总")
		}
		if err := writeJSON(out, Observation{Action: "workspace-ctl", OK: true, Mode: "read-only-observe", Report: report}); err != nil {
			return 1
		}
		return 0
	}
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

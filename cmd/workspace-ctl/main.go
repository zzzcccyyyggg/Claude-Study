package main

import (
	"context"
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

// ApplyReport is emitted only by the explicit --apply-target boundary. The
// default --offline and --plan modes never construct this report.
type ApplyReport struct {
	Action       string                      `json:"action"`
	OK           bool                        `json:"ok"`
	Mode         string                      `json:"mode"`
	Target       string                      `json:"target"`
	Command      workspace.Command           `json:"command"`
	Execution    string                      `json:"execution"`
	HostEffects  string                      `json:"hostEffects"`
	RequiresRoot bool                        `json:"requiresRoot"`
	Report       hostinstall.ExecutionReport `json:"report"`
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

func runTargetApply(target string, commandArgs []string, out io.Writer) int {
	if len(commandArgs) > 0 && commandArgs[0] == "--" {
		commandArgs = commandArgs[1:]
	}
	if len(commandArgs) == 0 {
		return fail(out, 2, "主机执行", "目标根执行需要工作区子命令")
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
		return fail(out, 2, "主机执行", "目标根目录或主机命令无效")
	}
	executor := hostinstall.NewExecutor(hostinstall.NewLinuxStepRunner(nil), true)
	report, err := executor.Execute(context.Background(), plan)
	if err != nil {
		step, message := applyFailure(err)
		return fail(out, 3, step, message)
	}
	hostEffects := "none"
	if plan.MutatesHost {
		hostEffects = "changed"
	}
	if err := writeJSON(out, ApplyReport{
		Action:       "workspace-ctl",
		OK:           true,
		Mode:         "linux-apply",
		Target:       plan.Target,
		Command:      cmd,
		Execution:    "applied",
		HostEffects:  hostEffects,
		RequiresRoot: plan.RequiresRoot,
		Report:       report,
	}); err != nil {
		return 1
	}
	return 0
}

func applyFailure(err error) (string, string) {
	switch {
	case errors.Is(err, hostinstall.ErrExecutorPlatform):
		return "Linux 执行器", "主机执行仅允许 Linux"
	case errors.Is(err, hostinstall.ErrExecutorPrivilege):
		return "Linux 执行器", "主机执行需要 root"
	case errors.Is(err, hostinstall.ErrExecutorDisabled):
		return "Linux 执行器", "主机变更未显式启用"
	case errors.Is(err, hostinstall.ErrLinuxStepUnsupported):
		return "固定步骤", "该主机步骤尚未绑定安全的 Linux 实现"
	case errors.Is(err, hostinstall.ErrExecutorRunner):
		return "固定步骤", "未配置 Linux 步骤执行器"
	case errors.Is(err, hostinstall.ErrExecutorPlan):
		return "主机执行", "执行计划在执行前校验失败"
	default:
		return "固定步骤", "固定 Linux 步骤执行失败"
	}
}

func run(argv []string, out io.Writer) int {
	return runWithInput(argv, os.Stdin, out)
}

// Match the original one-line JSON reply in this mode. Existing plan and
// Linux execution modes retain their own reports and failure envelope.
func runOfflineCopy(args []string, in io.Reader, out io.Writer) int {
	failure := func(code int, step, message string) int {
		if writeJSON(out, map[string]any{"ok": false, "code": code, "step": step, "message": message}) != nil {
			return 1
		}
		return code
	}
	if len(args) < 2 {
		return failure(2, "离线目录", "--offline-root 需要一个绝对目录和工作区子命令")
	}
	root, args := args[0], args[1:]
	if args[0] == "--" {
		args = args[1:]
	}
	data, err := workspace.RunOfflineRoot(root, args, in)
	if err != nil {
		var op *workspace.SetupError
		var usage *workspace.UsageError
		var capacity *workspace.AllocationError
		switch {
		case errors.As(err, &op):
			return failure(op.Code, op.Step, op.Message)
		case errors.As(err, &usage):
			return failure(usage.Code, usage.Step, usage.Message)
		case errors.As(err, &capacity):
			return failure(capacity.Code, capacity.Step, capacity.Message)
		default:
			return failure(6, "离线目录", "离线操作失败")
		}
	}
	if writeJSON(out, map[string]any{"ok": true, "data": data}) != nil {
		return 1
	}
	return 0
}

// The offline copy has its own strict allowlist. It never falls through to
// the Linux runner or reads stdin for a command that does not need a body.
func runWithInput(argv []string, in io.Reader, out io.Writer) int {
	if len(argv) > 0 && argv[0] == "--offline-root" {
		return runOfflineCopy(argv[1:], in, out)
	}
	if len(argv) > 0 && argv[0] == "--plan-target" {
		if len(argv) < 2 {
			return fail(out, 2, "目标根计划", "--plan-target 需要绝对目录和工作区子命令")
		}
		return runTargetPlan(argv[1], argv[2:], out)
	}
	if len(argv) > 0 && argv[0] == "--apply-target" {
		if len(argv) < 2 {
			return fail(out, 2, "主机执行", "--apply-target 需要绝对目录和工作区子命令")
		}
		return runTargetApply(argv[1], argv[2:], out)
	}
	if len(argv) > 0 && argv[0] == "--target-root" {
		if len(argv) < 3 || (argv[2] != "--plan" && argv[2] != "--apply") {
			return fail(out, 2, "目标根入口", "--target-root 需要绝对目录、--plan 或 --apply 和工作区子命令")
		}
		if argv[2] == "--apply" {
			return runTargetApply(argv[1], argv[3:], out)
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
		return fail(out, 2, "入口边界", "默认入口无副作用，主机执行需要显式 --apply-target 并满足 Linux/root")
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

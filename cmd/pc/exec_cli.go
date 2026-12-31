package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// safeVMJobID is intentionally narrower than vmproto's general job ID. The
// public pc command only accepts receipts issued by the station adapter, which
// are vm- followed by the 26-character worker token. This prevents a caller
// from using the output or signal endpoints as a generic job oracle.
var safeVMJobID = regexp.MustCompile(`^vm-[a-z2-7]{26}$`)

func validSafeVMJobID(id string) bool {
	return safeVMJobID.MatchString(id) && (vmproto.ExecRead{ID: id}).Validate() == nil
}

// parseSafeExecArgs accepts a deliberately small command grammar. A project
// directory and environment are excluded because pc has no assistant turn or
// project grant to bind them to. The command itself is checked again with
// station.ValidLocalCheck before it crosses the gate boundary.
func parseSafeExecArgs(args []string) (station.NativeCommand, error) {
	var q station.NativeCommand
	separator := false
	positional := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !separator {
			switch arg {
			case "--bg":
				q.Bg = true
				continue
			case "--", "--命令":
				separator = true
				continue
			case "--project", "--在", "--项目":
				return station.NativeCommand{}, errors.New("直接 pc exec 不允许访问项目目录")
			case "-e", "--env", "--环境":
				return station.NativeCommand{}, errors.New("直接 pc exec 不允许注入环境")
			case "--timeout", "--超时", "--timeout-sec", "--超时秒":
				if i+1 >= len(args) {
					return station.NativeCommand{}, errors.New("超时参数缺失")
				}
				n, err := strconv.Atoi(args[i+1])
				if err != nil || n < 0 || n > 30*60 {
					return station.NativeCommand{}, errors.New("超时参数无效")
				}
				q.TimeoutSec = n
				i++
				continue
			default:
				if strings.HasPrefix(arg, "-") {
					return station.NativeCommand{}, errors.New("受控 exec 选项无效")
				}
			}
		}
		positional = append(positional, arg)
	}
	if len(positional) == 0 {
		return station.NativeCommand{}, errors.New("用法：pc exec [--bg] [--timeout 秒] -- 命令 参数 ...")
	}
	q.Argv = positional
	if q.Project != "" || len(q.Env) != 0 || !station.ValidLocalCheck(q) {
		return station.NativeCommand{}, errors.New("只允许无项目、无环境的受控 exec")
	}
	return q, nil
}

func validateSafeExecReceipt(job proto.ActiveJob) error {
	if !validSafeVMJobID(job.ID) {
		return errors.New("exec 回执编号无效")
	}
	if job.Task != "" && job.Task != "虚拟机命令" {
		return errors.New("exec 回执任务类型无效")
	}
	if job.State == "" {
		return errors.New("exec 回执状态缺失")
	}
	return nil
}

type safeExecReport struct {
	ID     string `json:"id"`
	Task   string `json:"task"`
	State  string `json:"state"`
	Code   int    `json:"code"`
	Stdout string `json:"stdout,omitempty"`
}

func printSafeExecReport(report safeExecReport, jsonOut bool) error {
	if jsonOut {
		return printJSON(report)
	}
	if report.Stdout != "" {
		if _, err := fmt.Fprint(os.Stdout, report.Stdout); err != nil {
			return err
		}
	}
	if report.Code != 0 {
		return fmt.Errorf("exec 退出码 %d", report.Code)
	}
	return nil
}

func readSafeExec(c *client, job proto.ActiveJob, jsonOut bool) error {
	if err := validateSafeExecReceipt(job); err != nil {
		return err
	}
	output, code, err := readTool(c, job)
	if err != nil {
		return err
	}
	state := "done"
	if code != 0 {
		state = "failed"
	}
	return printSafeExecReport(safeExecReport{ID: job.ID, Task: "虚拟机命令", State: state, Code: code, Stdout: output}, jsonOut)
}

func runSafeExec(c *client, args []string, jsonOut bool) error {
	q, err := parseSafeExecArgs(args)
	if err != nil {
		return err
	}
	var job proto.ActiveJob
	if err = c.call("exec", q, &job); err != nil {
		return err
	}
	if err = validateSafeExecReceipt(job); err != nil {
		return err
	}
	if q.Bg {
		if jsonOut {
			return printJSON(job)
		}
		_, err = fmt.Fprintf(os.Stdout, "%s\t%s\t%s\n", job.ID, job.State, job.Task)
		return err
	}
	return readSafeExec(c, job, jsonOut)
}

func waitSafeExec(c *client, id string, jsonOut bool) error {
	if !validSafeVMJobID(id) {
		return errors.New("exec 任务编号无效")
	}
	return readSafeExec(c, proto.ActiveJob{ID: id, Task: "虚拟机命令", State: "running"}, jsonOut)
}

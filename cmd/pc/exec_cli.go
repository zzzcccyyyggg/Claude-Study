package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"time"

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
	if job.Task != "虚拟机命令" {
		return errors.New("exec 回执任务类型无效")
	}
	if pcJobStates[job.State] == "" {
		return errors.New("exec 回执状态无效")
	}
	return nil
}

type safeExecReport struct {
	ID         string `json:"id"`
	Task       string `json:"task"`
	State      string `json:"state"`
	Code       int    `json:"code"`
	DurationMs int64  `json:"durationMs,omitempty"`
	TimedOut   bool   `json:"timedOut,omitempty"`
	Cancelled  bool   `json:"cancelled,omitempty"`
	Stdout     string `json:"stdout,omitempty"`
}

// Direct checks require contiguous output. Unlike a tool installation log,
// accepting a rotated or short reply could hide part of the check result.
// Decode the same exit envelope on both paths before publishing any text.
func readTool(c *client, job proto.ActiveJob) (safeExecReport, error) {
	var text strings.Builder
	var decoder toolchainDecoder
	var off int64
	for i := 0; i < maxToolReadSegments; i++ {
		var raw json.RawMessage
		q := vmproto.ExecRead{ID: job.ID, Offset: off, Max: maxRead, WaitMs: 10000}
		if err := nativeRequest(context.Background(), c, "exec.read", q, &raw, 45*time.Second, currentPortClock.sleep); err != nil {
			return safeExecReport{}, commandError(err, "pc jobs")
		}
		f, err := decodeToolchainFrame(raw, off)
		if err != nil {
			return safeExecReport{}, err
		}
		if f.start != off || f.next-f.start != int64(len(f.data)) {
			return safeExecReport{}, errors.New("命令分段偏移无效")
		}
		segment := decoder.decode(f.data, f.done)
		if text.Len()+len(segment) > maxToolReadBytes {
			return safeExecReport{}, errors.New("命令输出超出大小限制")
		}
		text.WriteString(segment)
		if !f.done {
			if f.exit != nil {
				return safeExecReport{}, errToolchainExit
			}
			off = f.next
			continue
		}
		exit, _, err := decodeToolchainExit(job, f.exit)
		if err != nil {
			return safeExecReport{}, err
		}
		return safeExecReport{ID: exit.ID, Task: job.Task, State: exit.State, Code: exit.Code, DurationMs: exit.DurationMs,
			Cancelled: exit.Cancelled, TimedOut: exit.TimedOut, Stdout: text.String()}, nil
	}
	return safeExecReport{}, errors.New("命令输出超时")
}

func printSafeExecReport(report safeExecReport, jsonOut bool) error {
	if jsonOut {
		if err := printJSON(report); err != nil {
			return err
		}
		if report.State != "done" {
			return reportedExit(1)
		}
		return nil
	}
	if report.Stdout != "" {
		if _, err := fmt.Fprint(os.Stdout, report.Stdout); err != nil {
			return err
		}
	}
	switch {
	case report.TimedOut:
		return fmt.Errorf("exec 退出码 %d（超时）", report.Code)
	case report.Cancelled:
		return fmt.Errorf("exec 退出码 %d（已取消）", report.Code)
	case report.Code != 0:
		return fmt.Errorf("exec 退出码 %d", report.Code)
	}
	return nil
}

func readSafeExec(c *client, job proto.ActiveJob, jsonOut bool) error {
	if err := validateSafeExecReceipt(job); err != nil {
		return err
	}
	report, err := readTool(c, job)
	if err != nil {
		return err
	}
	return printSafeExecReport(report, jsonOut)
}

func runSafeExec(c *client, args []string, jsonOut bool) error {
	q, err := parseSafeExecArgs(args)
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err = c.commandCall("exec", q, &raw, "pc jobs"); err != nil {
		return err
	}
	var job proto.ActiveJob
	if _, ok := exactPCFields(raw, "id", "task", "state", "step", "message"); !ok || json.Unmarshal(raw, &job) != nil {
		return errors.New("exec 任务回执无效")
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
	job := proto.ActiveJob{ID: id, Task: "虚拟机命令", State: "running"}
	if cursor := loadOutputCursor(c, id, jsonOut); cursor.initial != nil {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return followNativeOutput(ctx, c, job, false, currentPortClock, cursor)
	}
	return readSafeExec(c, job, jsonOut)
}

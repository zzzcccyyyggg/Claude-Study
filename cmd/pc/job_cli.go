package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

const fixedJobWaitLimit = 30 * time.Minute

var pcJobID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var pcJobStates = map[string]string{
	"queued": "排队中", "running": "运行中", "cancelling": "正在取消",
	"done": "已完成", "cancelled": "已取消", "failed": "失败",
}

// Match the original fixed-job request deadline. A disconnect after a
// write leaves the outcome unknown and never counts as a refusal.
func (c *client) timedCall(kind string, body, out any) error {
	err := c.conn.SetDeadline(time.Now().Add(45 * time.Second))
	if err == nil {
		err = c.call(kind, body, out)
		_ = c.conn.SetDeadline(time.Time{})
	}
	return err
}

func pcConnectionLost(err error) bool {
	var transport net.Error
	return errors.As(err, &transport) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed)
}

func (c *client) fixedCall(kind string, body, out any) error {
	return c.commandCall(kind, body, out, "pc jobs")
}

func (c *client) commandCall(kind string, body, out any, hint string) error {
	return commandError(c.timedCall(kind, body, out), hint)
}

func commandError(err error, hint string) error {
	if err == nil {
		return nil
	}
	var remote *remoteError
	if errors.As(err, &remote) {
		code, message := pcDisplay(remote.Code, 40), pcDisplay(remote.Msg, 500)
		if message == "" {
			if code == "offline" {
				message = "本地算力站不在线（电脑没开机、没联网，或还没配对）"
			} else {
				reason := code
				if reason == "" {
					reason = "没说原因"
				}
				message = "本地算力站说做不了（" + reason + "）"
			}
		}
		return &remoteError{Code: code, Msg: message}
	}
	var transport net.Error
	if errors.As(err, &transport) && transport.Timeout() {
		return &remoteError{Code: "timeout", Msg: "本地算力站没有及时回复，稍后再试"}
	}
	if pcConnectionLost(err) {
		return &remoteError{Code: "offline", Msg: "本地算力站断开了（这一步不知道做完没有，连上以后用 " + hint + " 看一下）"}
	}
	return err
}

func jobLine(job proto.ActiveJob, step, message string) (string, error) {
	label := pcJobStates[job.State]
	if !pcJobID.MatchString(job.ID) || label == "" || job.Task == "" {
		return "", errors.New("算力站返回的任务编号或状态不对")
	}
	line := job.ID + "  " + pcDisplay(job.Task, 80) + "  " + label
	if step != "" {
		line += "  " + pcDisplay(step, 120)
	}
	if message != "" {
		line += "  " + pcDisplay(message, 300)
	}
	return line, nil
}

func runJobs(c *client, jsonOut bool) error {
	var out struct {
		Jobs []struct {
			proto.ActiveJob
			Step    string `json:"step"`
			Message string `json:"message"`
		} `json:"jobs"`
	}
	if err := c.fixedCall("jobs", struct{}{}, &out); err != nil {
		return err
	}
	if out.Jobs == nil {
		return errors.New("算力站返回的任务列表不对")
	}
	rows := make([]proto.ActiveJob, 0, len(out.Jobs))
	for _, job := range out.Jobs {
		line, err := jobLine(job.ActiveJob, job.Step, job.Message)
		if err != nil {
			return err
		}
		if jsonOut {
			// Keep the existing JSON extension limited to ActiveJob fields.
			rows = append(rows, job.ActiveJob)
		} else if _, err = fmt.Fprintln(os.Stdout, line); err != nil {
			return err
		}
	}
	if jsonOut {
		return printJSON(rows)
	}
	if len(out.Jobs) == 0 {
		_, err := fmt.Fprintln(os.Stdout, "还没有任务")
		return err
	}
	return nil
}

type fixedPlan struct {
	requests   []station.TaskRequest
	background bool
}

// Parse and validate every input before opening the command's connection.
// --bg may appear anywhere before --. Batch is a client-side operation.
func parseFixedPlan(args []string) (fixedPlan, error) {
	background := false
	separator := false
	positional := make([]string, 0, len(args))
	for _, arg := range args {
		if !separator {
			switch arg {
			case "--bg":
				background = true
				continue
			case "--":
				separator = true
				continue
			}
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return fixedPlan{}, errors.New("用法：pc run 任务 [参数…] [--bg]")
			}
		}
		positional = append(positional, arg)
	}
	if len(positional) == 0 {
		return fixedPlan{}, errors.New("用法：pc run 任务 [参数…] [--bg]")
	}
	q := station.TaskRequest{Task: positional[0], Args: positional[1:]}
	if q.Task == "图片批量" {
		return imagePlan(q.Args, background)
	}
	if err := q.Validate(); err != nil {
		return fixedPlan{}, fmt.Errorf("用法：pc run 任务 [参数…] [--bg]（%w）", err)
	}
	if q.Task == "ZIP打包" {
		seen := make(map[string]bool, len(q.Args))
		for _, path := range q.Args {
			key := strings.ToUpper(path)
			if seen[key] {
				return fixedPlan{}, errors.New("用法：pc run ZIP打包 文件1 [文件2 …]（文件名不能重复）")
			}
			seen[key] = true
		}
	}
	return fixedPlan{requests: []station.TaskRequest{q}, background: background}, nil
}

// The single-request parser never returns a batch as a station task.
func parseFixedRunArgs(args []string) (station.TaskRequest, bool, error) {
	plan, err := parseFixedPlan(args)
	if err != nil {
		return station.TaskRequest{}, false, err
	}
	if len(plan.requests) != 1 {
		return station.TaskRequest{}, false, errors.New("图片批量需要逐张提交")
	}
	return plan.requests[0], plan.background, nil
}

func fixedJobDone(state string) bool {
	switch state {
	case "done", "failed", "cancelled":
		return true
	default:
		return false
	}
}

// validateFixedJobReceipt applies the client-side boundary checks before a
// task receipt is printed or used for another wait/cancel request. The gate
// is the authority for the task, but a malformed or VM-scoped receipt must not
// be allowed to masquerade as a fixed job on the direct pc CLI.
func validateFixedJobReceipt(info station.JobInfo, wantTask string) error {
	if !pcJobID.MatchString(info.ID) || strings.HasPrefix(info.ID, "vm-") || info.Task == "" || pcJobStates[info.State] == "" {
		return errors.New("算力站返回的任务编号或状态不对")
	}
	if wantTask != "" && info.Task != wantTask {
		return errors.New("算力站返回的任务名称不对")
	}
	return nil
}

// Check the envelope before choosing a task-specific result. encoding/json
// otherwise accepts a later "Task" or "State" in place of the original key.
// In a batch the caller still treats a decoding failure as a transport stop.
func checkFixedReply(raw json.RawMessage, info station.JobInfo, id, task string, vmCancel bool) error {
	if !nativeObject(raw) {
		return errNativeReply
	}
	if _, clean := exactPCFields(raw, "id", "task", "state", "step", "message", "checksum", "unpacked",
		"loudness", "csv", "stats", "query", "video", "frame", "output", "script"); !clean {
		return errors.New("算力站回复格式无效")
	}
	if id != "" && info.ID != id {
		return errors.New("算力站返回的任务编号或状态不对")
	}
	if vmCancel {
		return nil
	}
	if err := validateFixedJobReceipt(info, task); err != nil {
		return err
	}
	_, err := fixedResultSummary(raw, info, "")
	return err
}

// Preserve the original JSON until fields whose zero values are valid have
// been checked. The request and reply still use the same fixed-job deadline.
func (c *client) fixedReceipt(kind string, req any, id, task string) (station.JobInfo, error) {
	var raw json.RawMessage
	if err := c.fixedCall(kind, req, &raw); err != nil {
		return station.JobInfo{}, err
	}
	var info station.JobInfo
	decodeErr := json.Unmarshal(raw, &info)
	if err := checkFixedReply(raw, info, id, task, kind == "cancel" && strings.HasPrefix(id, "vm-")); err != nil {
		return station.JobInfo{}, err
	}
	if decodeErr != nil {
		return station.JobInfo{}, errors.New("算力站回复格式无效")
	}
	return info, nil
}

// waitFixedJob polls the station's non-blocking wait endpoint until it has a
// terminal receipt. The station keeps the authoritative result and task ID.
func waitFixedJob(c *client, id string, limit time.Duration) (station.JobInfo, error) {
	return followFixedJob(c, id, "", limit, nil)
}

func followFixedJob(c *client, id, task string, limit time.Duration, observe func(station.JobInfo) error) (station.JobInfo, error) {
	if !pcJobID.MatchString(id) {
		return station.JobInfo{}, errors.New("任务编号无效")
	}
	deadline := time.Now().Add(limit)
	for {
		info, err := c.fixedReceipt("wait", station.TaskAction{ID: id}, id, task)
		if err != nil {
			return station.JobInfo{}, err
		}
		task = info.Task
		if observe != nil {
			if err := observe(info); err != nil {
				return station.JobInfo{}, err
			}
		}
		if fixedJobDone(info.State) {
			return info, nil
		}
		if time.Now().After(deadline) {
			return info, &remoteError{Code: "timeout", Msg: "任务等待超时"}
		}
		time.Sleep(min(time.Second, time.Until(deadline)))
	}
}

// pc wait may refer to a completed controlled program. Display only the
// returned summary. This path cannot submit a program or invoke a tool.
func waitedScriptSummary(s *station.ScriptResult) string {
	programOutput := func(text string) string {
		lines := strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n")
		for i, line := range lines {
			lines[i] = safeScriptText(line)
		}
		return strings.TrimRight(strings.Join(lines, "\n"), "\n")
	}
	var lines []string
	if s.Stdout != "" {
		lines = append(lines, "—— 程序的标准输出 ——\n"+programOutput(s.Stdout))
	}
	if s.Stderr != "" {
		lines = append(lines, "—— 程序的标准错误 ——\n"+programOutput(s.Stderr))
	}
	tail := fmt.Sprintf("退出码 %d", s.Exit)
	if s.Error != "" {
		tail += "（" + pcDisplay(s.Error, 200) + "）"
	}
	if s.Written > 0 {
		tail += "，往文件夹里写了 " + statusSize(float64(s.Written))
	}
	tail += fmt.Sprintf("，用时 %.1f 秒", s.Seconds)
	if s.Truncated {
		tail += "（输出太长，只显示前面的部分）"
	}
	return strings.Join(append(lines, tail), "\n")
}

// Emit the first receipt and each changed line. A JSON caller gets a single
// final value from the outer command, never a mixture of logs and JSON.
func fixedProgress(source string, jsonOut bool) func(station.JobInfo) error {
	return fixedProgressWithDigest(source, jsonOut, "")
}

func fixedProgressWithDigest(source string, jsonOut bool, expected string) func(station.JobInfo) error {
	last := ""
	return func(info station.JobInfo) error {
		if info.Task == "受控程序" && info.State == "done" {
			if err := scriptJobValid(info); err != nil {
				return errors.New("算力站返回的受控程序结果不完整")
			}
		}
		summary, err := fixedResultSummary(nil, info, expected)
		if err != nil {
			return err
		}
		if jsonOut {
			return nil
		}
		line, err := jobLine(proto.ActiveJob{ID: info.ID, Task: info.Task, State: info.State}, info.Step, info.Message)
		if err != nil {
			return err
		}
		if source != "" {
			line = "「" + safeScriptText(source) + "」 → " + line
		}
		if summary != "" {
			line += "\n" + summary
		}
		if info.State == "done" && info.Task == "受控程序" {
			line += "\n" + waitedScriptSummary(info.Script)
		}
		if line != last {
			last = line
			_, err = fmt.Fprintln(os.Stdout, line)
		}
		return err
	}
}

func reportFixedResult(info station.JobInfo, wait, jsonOut bool) error {
	if jsonOut {
		if err := printJSON(info); err != nil {
			return err
		}
	}
	if wait && (info.State != "done" || info.Task == "受控程序" && info.Script != nil &&
		(info.Script.Exit != 0 || info.Script.Error != "")) {
		return reportedExit(1)
	}
	return nil
}

func runFixedJob(c *client, args []string, jsonOut bool) error {
	plan, err := parseFixedPlan(args)
	if err != nil {
		return err
	}
	return plan.submit(c, jsonOut)
}

func (plan fixedPlan) submit(c *client, jsonOut bool) error {
	if len(plan.requests) > 1 {
		return plan.submitImages(c, jsonOut)
	}
	q := plan.requests[0]
	info, err := c.fixedReceipt("run", q, "", q.Task)
	if err != nil {
		return err
	}
	var expected string
	if q.Task == "文件校验" && len(q.Args) == 2 {
		expected = q.Args[1]
	}
	progress := fixedProgressWithDigest("", jsonOut, expected)
	if err := progress(info); err != nil {
		return err
	}
	if !plan.background && !fixedJobDone(info.State) {
		final, err := followFixedJob(c, info.ID, q.Task, fixedJobWaitLimit, progress)
		if err != nil {
			return err
		}
		info = final
	}
	return reportFixedResult(info, !plan.background, jsonOut)
}

func waitFixedJobCommand(c *client, args []string, jsonOut bool) error {
	if len(args) != 1 || !pcJobID.MatchString(args[0]) {
		return errors.New("用法：pc wait 任务编号")
	}
	if strings.HasPrefix(args[0], "vm-") {
		if !validSafeVMJobID(args[0]) {
			return errors.New("exec 任务编号无效")
		}
		return waitSafeExec(c, args[0], jsonOut)
	}
	info, err := followFixedJob(c, args[0], "", fixedJobWaitLimit, fixedProgress("", jsonOut))
	if err != nil {
		return err
	}
	return reportFixedResult(info, true, jsonOut)
}

func cancelFixedJob(c *client, args []string, jsonOut bool) error {
	if len(args) != 1 || !pcJobID.MatchString(args[0]) {
		return errors.New("用法：pc cancel 任务编号")
	}
	id := args[0]
	if strings.HasPrefix(id, "vm-") {
		if !validSafeVMJobID(id) {
			return errors.New("exec 任务编号无效")
		}
		if err := (vmproto.ExecSignal{ID: id, Signal: "term"}).Validate(); err != nil {
			return errors.New("exec 任务编号无效")
		}
	}
	info, err := c.fixedReceipt("cancel", station.TaskAction{ID: id}, id, "")
	if err != nil {
		return err
	}
	if err := fixedProgress("", jsonOut)(info); err != nil {
		return err
	}
	return reportFixedResult(info, false, jsonOut)
}

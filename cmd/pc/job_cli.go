package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"wscompute/station"
	"wscompute/vmproto"
)

const fixedJobWaitLimit = 30 * time.Minute

// parseFixedRunArgs accepts only the fixed-task grammar. The station performs
// the same validation again after the request crosses the gate boundary.
// --bg may appear anywhere before --, matching the assistant parser.
func parseFixedRunArgs(args []string) (station.TaskRequest, bool, error) {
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
			if strings.HasPrefix(arg, "-") {
				return station.TaskRequest{}, false, errors.New("固定任务选项无效")
			}
		}
		positional = append(positional, arg)
	}
	if len(positional) == 0 {
		return station.TaskRequest{}, false, errors.New("用法：pc run [--bg] 任务 [参数 ...]")
	}
	q := station.TaskRequest{Task: positional[0], Args: positional[1:]}
	if err := q.Validate(); err != nil {
		return station.TaskRequest{}, false, err
	}
	return q, background, nil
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
	if info.ID == "" || len(info.ID) > 64 || strings.ContainsAny(info.ID, "\r\n\x00") || strings.HasPrefix(info.ID, "vm-") {
		return errors.New("任务回执编号无效")
	}
	if info.Task == "" || wantTask != "" && info.Task != wantTask {
		return errors.New("任务回执类型不一致")
	}
	switch info.State {
	case "queued", "running", "cancelling", "done", "failed", "cancelled":
		return nil
	default:
		return errors.New("任务回执状态无效")
	}
}

// waitFixedJob polls the station's non-blocking wait endpoint until it has a
// terminal receipt. The station keeps the authoritative result and task ID.
func waitFixedJob(c *client, id string, limit time.Duration) (station.JobInfo, error) {
	if id == "" || len(id) > 64 || strings.ContainsAny(id, "\r\n\x00") {
		return station.JobInfo{}, errors.New("任务编号无效")
	}
	deadline := time.Now().Add(limit)
	var last station.JobInfo
	for {
		var info station.JobInfo
		if err := c.call("wait", station.TaskAction{ID: id}, &info); err != nil {
			return station.JobInfo{}, err
		}
		if info.ID != "" && info.ID != id {
			return station.JobInfo{}, errors.New("任务回执编号不一致")
		}
		if err := validateFixedJobReceipt(info, ""); err != nil {
			return station.JobInfo{}, err
		}
		last = info
		if fixedJobDone(info.State) {
			return info, nil
		}
		if time.Now().After(deadline) {
			return last, errors.New("任务等待超时")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func printFixedJob(info station.JobInfo, jsonOut bool) error {
	if jsonOut {
		return printJSON(info)
	}
	if info.ID == "" {
		return errors.New("任务回执缺少编号")
	}
	if _, err := fmt.Fprintf(os.Stdout, "%s\t%s\t%s\n", info.ID, info.State, info.Task); err != nil {
		return err
	}
	if info.Step != "" {
		if _, err := fmt.Fprintln(os.Stdout, info.Step); err != nil {
			return err
		}
	}
	if info.Message != "" {
		_, err := fmt.Fprintln(os.Stdout, info.Message)
		return err
	}
	return nil
}

func runFixedJob(c *client, args []string, jsonOut bool) error {
	q, background, err := parseFixedRunArgs(args)
	if err != nil {
		return err
	}
	var info station.JobInfo
	if err := c.call("run", q, &info); err != nil {
		return err
	}
	if err := validateFixedJobReceipt(info, q.Task); err != nil {
		return err
	}
	if !background && !fixedJobDone(info.State) {
		info, err = waitFixedJob(c, info.ID, fixedJobWaitLimit)
		if err != nil {
			return err
		}
	}
	return printFixedJob(info, jsonOut)
}

func waitFixedJobCommand(c *client, args []string, jsonOut bool) error {
	if len(args) != 1 {
		return errors.New("用法：pc wait 任务编号")
	}
	if strings.HasPrefix(args[0], "vm-") {
		if !validSafeVMJobID(args[0]) {
			return errors.New("exec 任务编号无效")
		}
		return waitSafeExec(c, args[0], jsonOut)
	}
	info, err := waitFixedJob(c, args[0], fixedJobWaitLimit)
	if err != nil {
		return err
	}
	return printFixedJob(info, jsonOut)
}

func cancelFixedJob(c *client, args []string, jsonOut bool) error {
	if len(args) != 1 {
		return errors.New("用法：pc cancel 任务编号")
	}
	id := args[0]
	if id == "" || len(id) > 64 || strings.ContainsAny(id, "\r\n\x00") {
		return errors.New("任务编号无效")
	}
	if strings.HasPrefix(id, "vm-") {
		if !validSafeVMJobID(id) {
			return errors.New("exec 任务编号无效")
		}
		if err := (vmproto.ExecSignal{ID: id, Signal: "term"}).Validate(); err != nil {
			return errors.New("exec 任务编号无效")
		}
	}
	var info station.JobInfo
	if err := c.call("cancel", station.TaskAction{ID: id}, &info); err != nil {
		return err
	}
	if info.ID != "" && info.ID != id {
		return errors.New("任务回执编号不一致")
	}
	if !strings.HasPrefix(id, "vm-") {
		if err := validateFixedJobReceipt(info, ""); err != nil {
			return err
		}
	}
	return printFixedJob(info, jsonOut)
}

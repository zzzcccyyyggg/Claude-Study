package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"wscompute/station"
)

const imageBatchUsage = "用法：pc run 图片批量 改尺寸 长边像素 | 转格式 jpg|png | 裁剪 x y 宽 高，参数后列出 2 至 20 个图片路径 [--bg]"

func imageOptionCount(task string) int {
	switch task {
	case "图片改尺寸", "图片转格式":
		return 1
	case "图片裁剪":
		return 4
	}
	return 0
}

func isImageTask(task string) bool { return imageOptionCount(task) != 0 }

func imagePlan(args []string, background bool) (fixedPlan, error) {
	usage := errors.New(imageBatchUsage)
	if len(args) == 0 {
		return fixedPlan{}, usage
	}
	task := "图片" + args[0]
	count := imageOptionCount(task)
	if count == 0 || len(args) < count+3 || len(args) > count+21 {
		return fixedPlan{}, usage
	}
	options, paths := args[1:count+1], args[count+1:]
	plan := fixedPlan{background: background}
	for _, source := range paths {
		// One independent receipt per position, even for repeated paths.
		q := station.TaskRequest{Task: task, Args: append([]string{source}, options...)}
		if q.Validate() != nil {
			return fixedPlan{}, usage
		}
		plan.requests = append(plan.requests, q)
	}
	return plan, nil
}

type imageReceipt struct {
	Source string           `json:"source"`
	Job    *station.JobInfo `json:"job,omitempty"`
	Error  string           `json:"error,omitempty"`
}

func jobFailure(err error) (string, string) {
	var remote *remoteError
	if errors.As(err, &remote) {
		return remote.Code, pcDisplay(remote.Error(), 500)
	}
	return "", pcDisplay(err.Error(), 500)
}

// The local client owns the queue of source files. Only an explicit busy
// refusal may cause a retry, and only after an earlier accepted job is polled.
func (plan fixedPlan) submitImages(c *client, jsonOut bool) error {
	rows := make([]imageReceipt, len(plan.requests))
	for i, q := range plan.requests {
		rows[i] = imageReceipt{Source: q.Args[0], Error: "未提交"}
	}
	code := 0
	finish := func(status int) error {
		if jsonOut {
			if err := printJSON(rows); err != nil {
				return err
			}
		}
		if status != 0 {
			return reportedExit(status)
		}
		return nil
	}
	var pending []int
	seen := make(map[string]bool)
	waitFirst := func(beforeRetry bool) int {
		idx := pending[0]
		pending = pending[1:]
		row := &rows[idx]
		number := row.Job.ID
		final, err := followFixedJob(c, number, row.Job.Task, fixedJobWaitLimit, fixedProgress(row.Source, jsonOut))
		if err == nil {
			row.Job = &final
			if final.State != "done" {
				code = 1
			}
			return 0
		}
		kind, message := jobFailure(err)
		row.Error = message
		source := safeScriptText(row.Source)
		switch kind {
		case "offline":
			fmt.Fprintln(os.Stderr, message)
			return 3
		case "timeout", "disabled", "paused":
			fmt.Fprintf(os.Stderr, "「%s」 → %s：%s。稍后可用 pc wait %s 查看\n", source, number, message, number)
			return 1
		}
		fmt.Fprintf(os.Stderr, "「%s」 → %s：%s\n", source, number, message)
		// Only a verified terminal receipt can release the next submission.
		// In particular an authorization failure is never a retry signal.
		if beforeRetry || kind == "unauthorized" || kind == "denied" || kind == "forbidden" {
			return 1
		}
		code = 1
		return 0
	}
	for i, q := range plan.requests {
		row := &rows[i]
		source := safeScriptText(row.Source)
		for {
			var raw json.RawMessage
			var job station.JobInfo
			err := c.fixedCall("run", q, &raw)
			if err == nil && !nativeObject(raw) {
				err = errNativeReply
			}
			if err == nil && json.Unmarshal(raw, &job) != nil {
				err = errors.New("算力站回复格式无效")
			}
			if err != nil {
				kind, message := jobFailure(err)
				if kind == "busy" && len(pending) > 0 && !plan.background {
					if stop := waitFirst(true); stop != 0 {
						return finish(stop)
					}
					continue
				}
				row.Error = message
				if kind == "offline" {
					fmt.Fprintf(os.Stderr, "「%s」：%s；连回后先用 pc jobs 核对提交状态\n", source, message)
					return finish(3)
				}
				fmt.Fprintf(os.Stderr, "「%s」：%s\n", source, message)
				if kind == "notfound" || kind == "badpath" || kind == "badimage" {
					code = 1
					break
				}
				fmt.Fprintf(os.Stderr, "已停止提交，余下 %d 张未提交；可用 pc jobs 查看已交任务\n", len(rows)-i-1)
				return finish(1)
			}
			err = checkFixedReply(raw, job, "", q.Task, false)
			if err == nil && seen[job.ID] {
				err = errors.New("任务回执编号重复")
			}
			if err != nil {
				row.Error = err.Error()
				fmt.Fprintf(os.Stderr, "「%s」：%s，可用 pc jobs 核对已交任务\n", source, err)
				code = 1
				break
			}
			seen[job.ID] = true
			row.Job, row.Error = &job, ""
			if err := fixedProgress(row.Source, jsonOut)(job); err != nil {
				return err
			}
			switch {
			case job.State == "failed" || job.State == "cancelled":
				code = 1
			case !plan.background && job.State != "done":
				pending = append(pending, i)
			}
			break
		}
	}
	for len(pending) != 0 {
		if stop := waitFirst(false); stop != 0 {
			return finish(stop)
		}
	}
	return finish(code)
}

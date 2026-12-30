package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

func (v pcScriptItem) blocked() bool {
	s := v.info.Script
	return s != nil && (restrictedContent([]byte(s.Stdout)) || restrictedContent([]byte(s.Stderr)))
}

func (v pcScriptItem) failed() bool {
	s := v.info.Script
	return v.info.State != "done" || s == nil || s.Exit != 0 || s.Error != "" || v.blocked()
}

func (v pcScriptItem) row() row {
	r := row{"source": v.source, "job": v.info.ID, "state": v.info.State}
	if !slotJobPending(v.info.State) {
		r["exit_code"] = 0
		if v.failed() {
			r["exit_code"] = 1
		}
	}
	if s := v.info.Script; s != nil {
		if v.blocked() {
			r["withheld"] = true
		} else {
			r["stdout"], r["truncated"] = s.Stdout, s.Truncated
		}
	}
	return r
}

func (v pcScriptItem) line(withSource bool) string {
	j := v.info
	labels := map[string]string{"queued": "排队中", "running": "运行中", "cancelling": "正在取消", "done": "已完成", "cancelled": "已取消", "failed": "失败"}
	line := fmt.Sprintf("%s  %s  %s", j.ID, scriptTask, labels[j.State])
	if withSource {
		line = "「" + pcVisible(v.source) + "」 → " + line
	}
	if j.Step != "" {
		line += "  " + pcVisible(j.Step)
	}
	if j.Message != "" {
		if restrictedContent([]byte(j.Message)) {
			return line + "  任务失败，详细信息已拦截"
		}
		msg := []rune(pcVisible(j.Message))
		line += "  " + string(msg[:min(len(msg), 300)])
	}
	if j.Script != nil {
		if v.blocked() {
			return line + "\n输出已被文件检查拦截。"
		}
		line += "\n" + pcScriptSummary(*j.Script)
	}
	return line
}

// Preserve the submission order independently of the order of explicit
// waits. Reserve space per item for the rest of the batch. CLI receipts
// still show the full validated result, up to the worker's output limit.
func (b *pcScriptBatch) answer() string {
	var lines []string
	const suffix = "\n（本次答复仅显示部分内容）"
	budget := (256<<10)/max(1, len(b.jobs)) - 1
	for _, item := range b.jobs {
		line := item.line(len(b.jobs) > 1)
		if len(line) > budget {
			n := budget - len(suffix)
			for !utf8.RuneStart(line[n]) {
				n--
			}
			line = line[:n] + suffix
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

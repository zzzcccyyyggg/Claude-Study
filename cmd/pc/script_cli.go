package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
	"wscompute/proto"
	"wscompute/station"
)

const scriptWaitLimit = 60 * time.Minute

// parseScriptArgs mirrors the original pc script grammar. A batch uses :::
// separators, or treats each program path as a separate item when --并行 is
// supplied without separators. The station repeats the validation after the
// frame crosses the gate boundary.
func parseScriptArgs(args []string) (station.ScriptBatch, bool, error) {
	usage := "用法：pc script [--bg] 项目/子文件夹/程序.py|.js|.wasm [参数…]，或 pc script [--bg] --并行 N 程序1 [参数…] ::: 程序2 [参数…]"
	bad := func(message string) (station.ScriptBatch, bool, error) {
		if message == "" {
			message = usage
		}
		return station.ScriptBatch{}, false, errors.New(message)
	}
	background, parallel := false, 0
	for len(args) > 0 && (args[0] == "--bg" || args[0] == "--并行") {
		if args[0] == "--bg" {
			background = true
			args = args[1:]
			continue
		}
		if parallel != 0 || len(args) < 2 {
			return bad(usage)
		}
		parallel = parseScriptParallel(args[1])
		args = args[2:]
	}
	if n := len(args); parallel == 0 && n >= 4 && args[n-2] == "--并行" && scriptTailPaths(args[:n-2]) {
		parallel = parseScriptParallel(args[n-1])
		args = args[:n-2]
	}
	if parallel < 0 {
		return bad(usage)
	}
	groups := [][]string{args}
	if parallel != 0 {
		groups = scriptGroups(args)
		if len(groups) < 2 || len(groups) > 20 {
			return bad(usage)
		}
	}
	batch := station.ScriptBatch{Parallel: max(parallel, 1)}
	for _, group := range groups {
		if len(group) == 0 || !scriptProgramPath(group[0]) {
			return bad(usage)
		}
		if len(group)-1 > 64 {
			return bad("pc：给程序的参数最多 64 个，每个最长 4096 字节，不能有控制字符（含换行）")
		}
		for _, arg := range group[1:] {
			if len(arg) > 4096 || !utf8.ValidString(arg) || strings.IndexFunc(arg, unicode.IsControl) >= 0 {
				return bad("pc：给程序的参数最多 64 个，每个最长 4096 字节，不能有控制字符（含换行）")
			}
		}
		batch.Programs = append(batch.Programs, station.ScriptCommand{Program: group[0], Args: append([]string{}, group[1:]...)})
	}
	if len(batch.Programs) == 0 {
		return bad(usage)
	}
	var body any = batch
	if parallel == 0 {
		body = batch.Programs[0]
	}
	raw, err := json.Marshal(body)
	if err != nil || len(raw)+len(`{"t":"script","id":1,"body":}`) > proto.MaxFrame {
		return bad("本批程序参数合计超过 1 MiB，请分批提交")
	}
	if _, err := station.DecodeScripts(raw); err != nil {
		return station.ScriptBatch{}, false, err
	}
	return batch, background, nil
}

func parseScriptParallel(raw string) int {
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 16 || strconv.Itoa(n) != raw {
		return -1
	}
	return n
}

func scriptProgramPath(value string) bool {
	if len(value) > 1024 || strings.Count(value, "/") < 2 {
		return false
	}
	parts := strings.Split(value, "/")
	if len(parts) > 32 {
		return false
	}
	ext := strings.ToLower(parts[len(parts)-1])
	if !strings.HasSuffix(ext, ".py") && !strings.HasSuffix(ext, ".js") && !strings.HasSuffix(ext, ".wasm") {
		return false
	}
	for _, part := range parts {
		if !station.ValidSharedName(part) {
			return false
		}
	}
	return true
}

func scriptTailPaths(args []string) bool {
	all := true
	for _, value := range args {
		if value == ":::" {
			return true
		}
		all = all && scriptProgramPath(value)
	}
	return all
}

func scriptGroups(args []string) [][]string {
	groups := [][]string{}
	start := 0
	for i, value := range args {
		if value == ":::" {
			groups = append(groups, args[start:i])
			start = i + 1
		}
	}
	if start != 0 {
		return append(groups, args[start:])
	}
	for i := range args {
		groups = append(groups, args[i:i+1])
	}
	return groups
}

func scriptJobValid(info station.JobInfo) error {
	if err := validateFixedJobReceipt(info, "受控程序"); err != nil {
		return err
	}
	if info.Script == nil {
		if info.State == "done" {
			return errors.New("受控程序回执缺少结果")
		}
		return nil
	}
	s := info.Script
	if s.Exit < 0 || len(s.Stdout) > 64<<10 || len(s.Stderr) > 64<<10 || !utf8.ValidString(s.Stdout) || !utf8.ValidString(s.Stderr) || !utf8.ValidString(s.Error) {
		return errors.New("受控程序回执无效")
	}
	return nil
}

func scriptSummary(info station.JobInfo) string {
	var out strings.Builder
	fmt.Fprintf(&out, "%s\t%s\t%s\n", info.ID, info.State, info.Task)
	if info.Script != nil {
		stdout := safeScriptText(info.Script.Stdout)
		stderr := safeScriptText(info.Script.Stderr)
		if stdout != "" {
			out.WriteString(stdout)
			if !strings.HasSuffix(stdout, "\n") {
				out.WriteByte('\n')
			}
		}
		if stderr != "" {
			out.WriteString(stderr)
			if !strings.HasSuffix(stderr, "\n") {
				out.WriteByte('\n')
			}
		}
		fmt.Fprintf(&out, "退出码 %d\n", info.Script.Exit)
	}
	if info.Message != "" {
		out.WriteString(info.Message)
		out.WriteByte('\n')
	}
	return out.String()
}

func unsafePCChar(r rune) bool {
	return r < 0x20 || r >= 0x7f && r <= 0x9f || r == 0x200e || r == 0x200f ||
		r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}

func safeScriptText(value string) string {
	var out strings.Builder
	for _, r := range value {
		if unsafePCChar(r) {
			out.WriteByte('?')
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func sanitizedScriptJob(info station.JobInfo) station.JobInfo {
	if info.Script != nil {
		copy := *info.Script
		copy.Stdout = safeScriptText(copy.Stdout)
		copy.Stderr = safeScriptText(copy.Stderr)
		copy.Error = safeScriptText(copy.Error)
		info.Script = &copy
	}
	info.Message = safeScriptText(info.Message)
	return info
}

func printScriptJob(info station.JobInfo, jsonOut bool) error {
	info = sanitizedScriptJob(info)
	if jsonOut {
		return printJSON(info)
	}
	_, err := fmt.Fprint(os.Stdout, scriptSummary(info))
	return err
}

func runScript(c *client, args []string, jsonOut bool) error {
	batch, background, err := parseScriptArgs(args)
	if err != nil {
		return err
	}
	var body any = batch.Programs[0]
	if len(batch.Programs) > 1 {
		body = batch
	}
	if len(batch.Programs) == 1 && batch.Parallel > 1 {
		body = batch
	}
	if len(batch.Programs) > 1 {
		var out struct {
			Jobs []station.JobInfo `json:"jobs"`
		}
		if err := c.call("script", body, &out); err != nil {
			return err
		}
		if len(out.Jobs) != len(batch.Programs) {
			return errors.New("受控程序批次回执数量不一致")
		}
		for _, info := range out.Jobs {
			if err := scriptJobValid(info); err != nil {
				return err
			}
		}
		if !background {
			for i, info := range out.Jobs {
				if !fixedJobDone(info.State) {
					out.Jobs[i], err = waitFixedJob(c, info.ID, scriptWaitLimit)
					if err != nil {
						return err
					}
					if err := scriptJobValid(out.Jobs[i]); err != nil {
						return err
					}
				}
			}
		}
		if jsonOut {
			jobs := make([]station.JobInfo, len(out.Jobs))
			for i, info := range out.Jobs {
				jobs[i] = sanitizedScriptJob(info)
			}
			return printJSON(jobs)
		}
		for _, info := range out.Jobs {
			if _, err := fmt.Fprint(os.Stdout, scriptSummary(info)); err != nil {
				return err
			}
		}
		return nil
	}
	var info station.JobInfo
	if err := c.call("script", body, &info); err != nil {
		return err
	}
	if err := scriptJobValid(info); err != nil {
		return err
	}
	if !background && !fixedJobDone(info.State) {
		info, err = waitFixedJob(c, info.ID, scriptWaitLimit)
		if err != nil {
			return err
		}
		if err := scriptJobValid(info); err != nil {
			return err
		}
	}
	return printScriptJob(info, jsonOut)
}

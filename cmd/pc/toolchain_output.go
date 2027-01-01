package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"wscompute/proto"
	"wscompute/vmproto"
)

type toolchainReport struct {
	ID         string `json:"id"`
	Task       string `json:"task"`
	State      string `json:"state"`
	Code       int    `json:"code"`
	DurationMs int64  `json:"durationMs"`
	TimedOut   bool   `json:"timedOut"`
	Cancelled  bool   `json:"cancelled"`
	Stdout     string `json:"stdout"`
}

type toolchainFrame struct {
	start, next int64
	done        bool
	data        []byte
	exit        json.RawMessage
}

func toolchainField(raw json.RawMessage, dest any) bool {
	return len(raw) > 0 && string(raw) != "null" && json.Unmarshal(raw, dest) == nil
}

func decodeToolchainFrame(raw json.RawMessage, offset int64) (toolchainFrame, error) {
	var f toolchainFrame
	if !toolchainObject(raw) {
		return f, errToolchainReply
	}
	var payload string
	fields, ok := exactPCFields(raw, "offset", "next", "done", "data", "exit")
	if !ok || !toolchainField(fields["offset"], &f.start) || !toolchainField(fields["next"], &f.next) ||
		f.start < offset || f.next < f.start || f.next-f.start > maxRead ||
		fields["done"] != nil && !toolchainField(fields["done"], &f.done) ||
		fields["data"] != nil && !toolchainField(fields["data"], &payload) {
		return f, errors.New("算力站回复的命令输出范围不对")
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || strings.ContainsAny(payload, "\r\n") {
		return f, errors.New("算力站回复的命令输出编码不对")
	}
	if int64(len(data)) > f.next-f.start {
		return f, errors.New("算力站回复的命令输出长度不对")
	}
	f.data, f.exit = data, fields["exit"]
	return f, nil
}

var errToolchainExit = errors.New("算力站回复的退出状态不对")

func decodeToolchainExit(job proto.ActiveJob, raw json.RawMessage) (toolchainReport, json.RawMessage, error) {
	out := toolchainReport{Task: job.Task, State: "done"}
	fields, ok := exactPCFields(raw, "id", "code", "durationMs", "timedOut", "cancelled", "signal", "trackedChanges")
	if !ok || !toolchainField(fields["id"], &out.ID) || out.ID != job.ID ||
		!toolchainField(fields["code"], &out.Code) || out.Code < -1 || out.Code > 255 ||
		!toolchainField(fields["durationMs"], &out.DurationMs) || out.DurationMs < 0 ||
		fields["timedOut"] != nil && !toolchainField(fields["timedOut"], &out.TimedOut) ||
		fields["cancelled"] != nil && !toolchainField(fields["cancelled"], &out.Cancelled) {
		return toolchainReport{}, nil, errToolchainExit
	}
	switch {
	case out.TimedOut:
		out.State = "failed"
	case out.Cancelled:
		out.State = "cancelled"
	case out.Code != 0:
		out.State = "failed"
	}
	return out, fields["trackedChanges"], nil
}

// Consume one malformed UTF-8 prefix per replacement, preserving incomplete
// sequences across adjacent frames. A rotation discards that pending prefix.
type toolchainDecoder struct {
	pending []byte
}

func (d *toolchainDecoder) decode(data []byte, final bool) string {
	if len(d.pending) != 0 {
		data = append(d.pending, data...)
		d.pending = nil
	}
	var text strings.Builder
	text.Grow(len(data))
	for len(data) != 0 {
		r, n := utf8.DecodeRune(data)
		if r == utf8.RuneError && n == 1 {
			if !utf8.FullRune(data) {
				if final {
					text.WriteRune(utf8.RuneError)
				} else {
					d.pending = append([]byte(nil), data...)
				}
				break
			}
			for n < len(data) && !utf8.FullRune(data[:n+1]) {
				n++
			}
		}
		switch {
		case r == '\t':
			text.WriteString("    ")
		case r != '\n' && unsafePCChar(r):
			text.WriteByte('?')
		default:
			text.WriteRune(r)
		}
		data = data[n:]
	}
	return text.String()
}

// Quoting is for display only. Change reports never trigger filesystem I/O.
var toolchainPathEscapes = strings.NewReplacer(`\\`, `\\`, `\u2028`, "\u2028", `\u2029`, "\u2029")

func quoteToolchainPath(path string) string {
	var buf, out strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(path)
	for _, r := range strings.TrimSuffix(buf.String(), "\n") {
		if unsafePCChar(r) {
			fmt.Fprintf(&out, "\\u%04x", r)
		} else {
			out.WriteRune(r)
		}
	}
	return toolchainPathEscapes.Replace(out.String())
}

func toolchainChanges(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	bad := []string{"未能核对项目变更清单"}
	var incomplete bool
	var paths []string
	fields, ok := exactPCFields(raw, "paths", "incomplete")
	if !ok || fields["incomplete"] != nil && !toolchainField(fields["incomplete"], &incomplete) ||
		fields["paths"] != nil && !toolchainField(fields["paths"], &paths) || len(paths) > 128 {
		return bad
	}
	var lines []string
	total := 0
	for i, path := range paths {
		total += len(path)
		if total > 24<<10 || !validSyncItemPath(path) || i > 0 && path <= paths[i-1] {
			return bad
		}
		if i == 0 {
			lines = append(lines, "命令运行期间有变化的同步文件：")
		}
		lines = append(lines, "  "+quoteToolchainPath(path))
	}
	if incomplete {
		lines = append(lines, "部分同步文件未能核对，变更清单可能不完整")
	}
	return lines
}

// The wire allows a short payload, an advanced starting offset after log
// rotation, and empty nonterminal long polls. Bound both the total output
// and the wait without treating a short page as end of file.
func pollToolchain(ctx context.Context, c *client, job proto.ActiveJob, jsonOut bool, clock portClock, cursor outputCursor) (toolchainReport, json.RawMessage, error) {
	var decoder toolchainDecoder
	var output strings.Builder
	offset, delivered := cursor.offset, cursor.offset
	complete := false
	defer func() { cursor.finish(delivered, complete) }()
	total := 0
	deadline := clock.now().Add(fixedJobWaitLimit)
	for clock.now().Before(deadline) {
		q := vmproto.ExecRead{ID: job.ID, Offset: offset, Max: maxRead, WaitMs: 10000}
		var raw json.RawMessage
		if err := nativeRequest(ctx, c, "exec.read", q, &raw, 45*time.Second, clock.sleep); err != nil {
			return toolchainReport{}, nil, commandError(err, "pc jobs")
		}
		frame, err := decodeToolchainFrame(raw, offset)
		if err != nil {
			return toolchainReport{}, nil, err
		}
		if frame.start > offset {
			decoder.pending = nil
			if !jsonOut {
				fmt.Fprintf(os.Stderr, "较早的 %d 字节输出已轮换\n", frame.start-offset)
			}
		}
		total += len(frame.data)
		text := decoder.decode(frame.data, frame.done)
		if total > maxToolReadBytes || jsonOut && output.Len()+len(text) > maxToolReadBytes {
			return toolchainReport{}, nil, errors.New("工具链输出超出大小限制")
		}
		if jsonOut {
			output.WriteString(text)
		} else if _, err := fmt.Fprint(os.Stdout, text); err != nil {
			return toolchainReport{}, nil, err
		}
		// A prefix held by the decoder has not appeared on the console.
		// Refetch it after an interruption, even across empty polls.
		offset = frame.next
		delivered = offset - int64(len(decoder.pending))
		if frame.done {
			out, changes, err := decodeToolchainExit(job, frame.exit)
			complete = err == nil
			out.Stdout = output.String()
			return out, changes, err
		}
		if frame.exit != nil && string(frame.exit) != "null" {
			return toolchainReport{}, nil, errToolchainExit
		}
	}
	return toolchainReport{}, nil, errors.New("工具链输出超时")
}

func waitToolchain(ctx context.Context, c *client, job proto.ActiveJob, jsonOut bool, clock portClock) error {
	return followNativeOutput(ctx, c, job, jsonOut, clock, loadOutputCursor(c, job.ID, jsonOut))
}

func followNativeOutput(ctx context.Context, c *client, job proto.ActiveJob, jsonOut bool, clock portClock, cursor outputCursor) error {
	// Interrupt only this pending read. Never cancel or resubmit the job.
	stop := context.AfterFunc(ctx, c.close)
	defer stop()
	out, changes, err := pollToolchain(ctx, c, job, jsonOut, clock, cursor)
	if err != nil {
		fmt.Fprintf(os.Stderr, "可用 pc jobs 查看，pc wait %s 接着取输出\n", job.ID)
		if ctx.Err() != nil {
			return reportedExit(130)
		}
		return err
	}
	if jsonOut {
		if err := printJSON(out); err != nil {
			return err
		}
	} else {
		reason := ""
		if out.TimedOut {
			reason = "（超时）"
		} else if out.Cancelled {
			reason = "（已取消）"
		}
		fmt.Fprintf(os.Stderr, "任务 %s 退出码 %d%s，用时 %.2f 秒\n", out.ID, out.Code, reason, float64(out.DurationMs)/1000)
		for _, line := range toolchainChanges(changes) {
			fmt.Fprintln(os.Stderr, line)
		}
	}
	if out.State != "done" {
		return reportedExit(1)
	}
	return nil
}

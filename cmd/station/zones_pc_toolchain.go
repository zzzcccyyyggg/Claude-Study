package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

const pcToolTask = "虚拟机工具链"

type pcToolReceipt struct {
	turn    string
	job     proto.ActiveJob
	check   pcCheckResult
	message string // only a validated exit summary, scoped to this turn
}

func pcToolID(id string) bool {
	return len(id) > 3 && strings.HasPrefix(id, "vm-") && (vmproto.ExecRead{ID: id}).Validate() == nil
}

// Expand groups in the client. The receiver accepts only an explicit list.
// An archive digest comes from the pinned catalog, never from argv.
func pcToolRequest(args []string) (vmproto.ToolchainRequest, error) {
	var q vmproto.ToolchainRequest
	if len(args) == 0 {
		return q, errNoTurn
	}
	q.Op = args[0]
	switch {
	case q.Op == "list" && len(args) == 1:
	case q.Op == "rm" && len(args) == 2:
		q.Tool = args[1]
	case q.Op == "add" && len(args) == 2:
		pins, err := vmproto.ClientCatalog()
		if err != nil {
			return q, errNoTurn
		}
		for _, p := range pins {
			if p.ID == args[1] {
				q.Tool, q.SHA256 = p.ID, p.SHA256
				break
			}
		}
	case q.Op == "apt" && len(args) == 3 && args[1] == "--组":
		switch args[2] {
		case "基础":
			q.Packages = []string{"jq", "rsync", "bc", "wget", "zstd", "sqlite3", "openssh-client", "cmake", "netcat-openbsd", "strace", "lsof", "htop"}
		case "浏览器":
			q.Packages = []string{"chromium"}
		default:
			return q, errNoTurn
		}
	case q.Op == "apt" && len(args) >= 2 && len(args) <= 33:
		q.Packages = slices.Clone(args[1:])
	default:
		return q, errNoTurn
	}
	if q.ValidateClient() != nil {
		return q, errNoTurn
	}
	return q, nil
}

var errPCRate = errors.New("每秒请求过多，请稍后再试")

// Only this precise pre-forward refusal is safe to retry. In particular,
// submission of the toolchain job itself always uses a single s.call.
func (s *localSlot) nativeRequest(ctx context.Context, t *labTask, kind string, q, v any) error {
	return pcNativeRetry(ctx, func() error { return s.callPC(t, kind, q, v, true) })
}

func pcNativeRetry(ctx context.Context, request func() error) error {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := request()
		if err != errPCRate || attempt == 3 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (s *localSlot) hasPCReceipt(turn string) bool {
	return slices.ContainsFunc(s.toolJobs, func(r pcToolReceipt) bool { return r.turn == turn })
}

// Only the requesting assistant can see these guest receipts. They never
// enter the fixed queue, the general jobs endpoint or durable history.
func (z *zoneSession) pcToolJobs(ctx context.Context, t *zoneTurn, n int) []station.JobSummary {
	s := z.slots[n]
	if s == nil || !s.hasPCReceipt(t.id) || !s.vmEnabled || !vmFilesAllowed(s.gateway.LocalStatus()) {
		return nil
	}
	if owner, slot, err := z.pcGuestOwner(ctx, zoneInput{Op: "pc-tool-wait", ID: t.id, Slot: n}); err != nil || slot != n || owner != t {
		return nil
	}
	var out []station.JobSummary
	for i := len(s.toolJobs) - 1; i >= 0; i-- {
		r := &s.toolJobs[i]
		if r.turn != t.id {
			continue
		}
		if r.liveCheck() && s.checkStatus(ctx, new(labTask), r, "wait") != nil {
			continue
		}
		out = append(out, station.JobSummary{ActiveJob: r.job, Message: r.message})
	}
	return out
}

func (z *zoneSession) pcToolchain(ctx context.Context, q zoneInput) (row, error) {
	t, n, err := z.pcGuestOwner(ctx, q)
	if err != nil {
		return nil, err
	}
	run, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if q.Op == "pc-tool-wait" || q.Op == "pc-exec-cancel" {
		if len(q.Params) != 1 || !pcToolID(q.Params[0]) {
			return nil, errNoTurn
		}
		// Like pc wait, try the selected station first. Never boot a guest,
		// create a worker or query an unowned job number to find a match.
		order := []int{n}
		for i := 1; i <= 3; i++ {
			if i != n {
				order = append(order, i)
			}
		}
		for _, slot := range order {
			s := z.slots[slot]
			if s == nil || !s.vmEnabled || s.proxy != nil || !vmFilesAllowed(s.gateway.LocalStatus()) {
				continue
			}
			for i := range s.toolJobs {
				r := &s.toolJobs[i]
				if r.turn != t.id || r.job.ID != q.Params[0] {
					continue
				}
				owner, actual, err := z.pcGuestOwner(run, zoneInput{Op: "pc-tool-wait", ID: t.id, Slot: slot})
				if err != nil || actual != slot || owner != t {
					return nil, errNoTurn
				}
				if r.job.Task == pcExecTask {
					return s.collectCheck(run, t, slot, q.Op, r, new(labTask))
				}
				if r.job.Task != pcToolTask || q.Op != "pc-tool-wait" {
					return nil, errNoTurn
				}
				return s.toolOutput(run, t, slot, q.Op, r, new(labTask))
			}
		}
		return nil, errNoTurn
	}
	req, err := pcToolRequest(q.Params)
	if err != nil {
		return nil, err
	}
	view, err := z.manager.LocaleStatus(t.work)
	if err != nil {
		return nil, errNoTurn
	}
	s, err := z.prepareStation(run, n, proto.WorkspaceRegion{Timezone: view.Identity.Timezone, Locale: view.Identity.Locale})
	if err != nil || !s.vmEnabled || s.proxy != nil {
		return nil, errNoTurn
	}
	defer func() { status := s.gateway.LocalStatus(); z.captureStation(t.work, n, &status) }()
	task := new(labTask)
	if err = s.pcGuestReady(run, task, req.Op == "add" || req.Op == "apt", false); err != nil {
		return nil, errNoTurn
	}
	var job proto.ActiveJob
	if err = s.call(task, "toolchain", req, &job); err != nil {
		if err.Error() != "bad_request invalid toolchain request" {
			return nil, errNoTurn
		}
		// The sampled desktop knows three newer pins absent from the guest.
		// The guest rejection precedes job allocation, so no output is read.
		out := pcReply(q.Op, t.work, n, 1, "")
		out["id"], out["fixture"], out["state"] = t.id, true, "rejected"
		out["request"], out["requests"], out["stderr"] = req, task.Trace, "invalid toolchain request"
		return out, nil
	}
	if !pcToolID(job.ID) || job.Task != pcToolTask || job.State != "done" && job.State != "failed" || slices.ContainsFunc(s.toolJobs, func(r pcToolReceipt) bool { return r.job.ID == job.ID }) {
		return nil, errNoTurn
	}
	receipt := s.rememberPCReceipt(pcToolReceipt{turn: t.id, job: job})
	out, err := s.toolOutput(run, t, n, q.Op, receipt, task)
	if err != nil {
		return nil, err
	}
	out["request"] = req
	return out, nil
}

func (s *localSlot) pcGuestReady(ctx context.Context, t *labTask, needsStream, check bool) error {
	capable := func(st proto.PcStatus) bool {
		if check {
			return st.StreamSupported && st.VMSyncSupported && !st.VMExecSupported
		}
		return st.VMToolchainSupported
	}
	var st proto.PcStatus
	if err := s.call(t, "status", struct{}{}, &st); err != nil {
		return err
	}
	ensure, err := vmFileStartup(st)
	if err != nil || !capable(st) {
		return errNoTurn
	}
	if ensure {
		if err := s.nativeRequest(ctx, t, "vm.ensure", struct{}{}, &struct{}{}); err != nil {
			return err
		}
		if needsStream && st.StreamSupported {
			deadline := time.Now().Add(12 * time.Second)
			for {
				st = proto.PcStatus{}
				if err := s.call(t, "status", struct{}{}, &st); err != nil {
					return err
				}
				pending, err := vmFileStartup(st)
				if err != nil || !capable(st) {
					return errNoTurn
				}
				if !pending || !time.Now().Before(deadline) {
					break
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(500 * time.Millisecond):
				}
			}
		} else {
			st = s.gateway.LocalStatus()
		}
	}
	// This guest supplies a local receipt channel only. No external proxy is
	// started and no connection is advertised to other modes.
	if !vmFilesAllowed(st) || st.VMState != "running" || !capable(st) || ctx.Err() != nil {
		return errNoTurn
	}
	return nil
}

// Preserve the distinction between missing fields and a real zero exit
// code, byte offset or duration. All three occur on valid receipts.
type pcOutputBytes []byte

func (p *pcOutputBytes) UnmarshalJSON(raw []byte) error {
	var encoded string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &encoded) != nil || strings.ContainsAny(encoded, "\r\n") {
		return errNoTurn
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return errNoTurn
	}
	*p = data
	return nil
}

type pcOutputFlag bool

func (p *pcOutputFlag) UnmarshalJSON(raw []byte) error {
	switch string(raw) {
	case "true":
		*p = true
	case "false":
		*p = false
	default:
		return errNoTurn
	}
	return nil
}

type pcReadOutput struct {
	Offset *int64        `json:"offset"`
	Next   *int64        `json:"next"`
	Data   pcOutputBytes `json:"data"`
	Done   pcOutputFlag  `json:"done"`
	Exit   *struct {
		ID        string          `json:"id"`
		Code      *int            `json:"code"`
		Duration  *int64          `json:"durationMs"`
		TimedOut  pcOutputFlag    `json:"timedOut"`
		Cancelled pcOutputFlag    `json:"cancelled"`
		Tracked   json.RawMessage `json:"trackedChanges"`
	} `json:"exit"`
}

func (s *localSlot) toolOutput(ctx context.Context, t *zoneTurn, n int, op string, receipt *pcToolReceipt, task *labTask) (row, error) {
	if !s.vmEnabled || s.proxy != nil || !vmFilesAllowed(s.gateway.LocalStatus()) {
		return nil, errNoTurn
	}
	return receipt.readOutput(t, n, op, task, func(req vmproto.ExecRead, r *pcReadOutput) error {
		return s.nativeRequest(ctx, task, "exec.read", req, r)
	})
}

// Save the display text only after the original page, exit and (for local
// checks) private-output validations succeed. A status poll alone, including
// one inside jobs, cannot supply an exit code or duration.
func (receipt *pcToolReceipt) readOutput(t *zoneTurn, n int, op string, task *labTask, read func(vmproto.ExecRead, *pcReadOutput) error) (row, error) {
	if receipt == nil || t == nil || t.id == "" || receipt.turn != t.id {
		return nil, errNoTurn
	}
	var terminal *pcReadOutput
	out, err := pcReadToolOutput(t, n, op, receipt.job, task, func(q vmproto.ExecRead, page *pcReadOutput) error {
		if err := read(q, page); err != nil {
			return err
		}
		if page.Done {
			terminal = page
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if receipt.job.Task == pcExecTask {
		out, err = receipt.finishCheck(out)
		if err != nil {
			return nil, err
		}
	}
	// pcReadToolOutput requires these exact fields before returning success.
	x := terminal.Exit
	receipt.message = vmagent.NativeExitMessage(vmproto.ExecExit{Code: *x.Code, DurationMs: *x.Duration, TimedOut: bool(x.TimedOut), Cancelled: bool(x.Cancelled)})
	return out, nil
}

func pcReadToolOutput(t *zoneTurn, n int, op string, job proto.ActiveJob, task *labTask, read func(vmproto.ExecRead, *pcReadOutput) error) (row, error) {
	q := vmproto.ExecRead{ID: job.ID, Max: vmproto.MaxRead, WaitMs: 10000}
	var lines []string
	if op == "pc-exec" {
		lines = append(lines, pcExecLine(job))
	}
	if op == "pc-toolchain" {
		state := "已完成"
		if job.State == "failed" {
			state = "失败"
		}
		lines = append(lines, fmt.Sprintf("%s  %s  %s", job.ID, job.Task, state))
	}
	var raw []byte
	var text strings.Builder
	// An idle child can outlive an exec.read long poll. It has produced
	// no data yet, so continue from exactly the same byte offset.
	emptyPolls := 0
	for {
		var r pcReadOutput
		if err := read(q, &r); err != nil || r.Offset == nil || r.Next == nil || *r.Offset < q.Offset || *r.Next < *r.Offset ||
			*r.Next-*r.Offset > vmproto.MaxRead || int64(len(r.Data)) > *r.Next-*r.Offset || text.Len()+len(raw)+len(r.Data) > 32<<20 {
			return nil, errNoTurn
		}
		if *r.Offset > q.Offset {
			lines = append(lines, fmt.Sprintf("较早的 %d 字节输出已轮换", *r.Offset-q.Offset))
			pcAppendDecoded(&text, raw, false)
			raw = nil
		}
		raw = append(raw, r.Data...)
		if !r.Done {
			if r.Exit != nil {
				return nil, errNoTurn
			}
			if *r.Next == q.Offset {
				emptyPolls++
				if job.Task != pcExecTask || emptyPolls > 4 {
					return nil, errNoTurn
				}
			} else {
				emptyPolls = 0
			}
			q.Offset = *r.Next
			continue
		}
		x := r.Exit
		if x == nil || x.ID != job.ID || x.Code == nil || *x.Code < -1 || *x.Code > 255 || x.Duration == nil || *x.Duration < 0 {
			return nil, errNoTurn
		}
		reason := ""
		if x.TimedOut {
			reason = "（超时）"
		} else if x.Cancelled {
			reason = "（已取消）"
		}
		code := 0
		if *x.Code != 0 || reason != "" {
			code = 1
		}
		if job.Task == pcExecTask {
			state := "done"
			if x.Cancelled {
				state = "cancelled"
			} else if code != 0 {
				state = "failed"
			}
			if job.State != "queued" && job.State != "running" && job.State != "cancelling" && job.State != state {
				return nil, errNoTurn
			}
			job.State = state
		} else if (code == 0) != (job.State == "done") {
			return nil, errNoTurn
		}
		lines = append(lines, fmt.Sprintf("任务 %s 退出码 %d%s，用时 %.2f 秒", job.ID, *x.Code, reason, float64(*x.Duration)/1000))
		lines = append(lines, pcTrackedChanges(x.Tracked)...)
		pcAppendDecoded(&text, raw, true)
		stdout := strings.Split(strings.TrimSuffix(text.String(), "\n"), "\n")
		for i, line := range stdout {
			stdout[i] = pcVisible(strings.ReplaceAll(line, "\t", "    "))
		}
		out := pcReply(op, t.work, n, code, strings.Join(stdout, "\n"))
		out["id"], out["job"], out["state"], out["task"] = t.id, job.ID, job.State, job.Task
		out["stderr"], out["duration_ms"], out["requests"], out["fixture"] = strings.Join(lines, "\n"), *x.Duration, task.Trace, true
		return out, nil
	}
}

package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"wscompute/proto"
	"wscompute/station"
)

// This task name and vm- IDs are the original client's receipt discriminator.
// The local launcher supplies a disposable disk and predefined checks only.
const pcExecTask = "虚拟机命令"

func pcExecState(state string) string {
	switch state {
	case "queued":
		return "排队中"
	case "running":
		return "运行中"
	case "cancelling":
		return "正在取消"
	case "done":
		return "已完成"
	case "cancelled":
		return "已取消"
	case "failed":
		return "失败"
	}
	return ""
}

func pcExecLine(j proto.ActiveJob) string {
	return j.ID + "  " + pcExecTask + "  " + pcExecState(j.State)
}

// A logical project is resolved only from this turn's private directory on
// the selected station. Cache the expected result at submission, so a later
// sync or overwrite cannot silently change the meaning of a receipt.
type pcCheckResult struct {
	verify     bool
	stdout     string
	privateDir string
}

func pcBindCheck(st *pcStage, c station.NativeCommand) (station.NativeCommand, pcCheckResult, bool) {
	bad := func() (station.NativeCommand, pcCheckResult, bool) {
		return station.NativeCommand{}, pcCheckResult{}, false
	}
	if !station.ValidLocalCheck(c) {
		return bad()
	}
	if c.Project == "" {
		return c, pcCheckResult{}, true
	}
	if c.Project != "in" || st == nil || st.request == "" || st.job != "" || st.project == "" {
		return bad()
	}
	c.Project = st.project
	exp := pcCheckResult{verify: true}
	if c.Argv[0] == "pwd" {
		exp.privateDir = "/home/dev/项目/" + st.project
		exp.stdout = pcSyncDir
		return c, exp, true
	}
	name := c.Argv[len(c.Argv)-1]
	f, ok := st.guests[pcSyncDir+"/"+name]
	if !ok || f.private != syncGuestPath(st.project, name) || f.meta.size < 0 || f.meta.digest == "" {
		return bad()
	}
	switch c.Argv[0] {
	case "sha256sum":
		exp.stdout = f.meta.digest + "  " + name
	case "wc":
		exp.stdout = fmt.Sprintf("%d %s", f.meta.size, name)
	default:
		return bad()
	}
	return c, exp, true
}

func (z *zoneSession) pcExec(ctx context.Context, q zoneInput) (row, error) {
	t, n, err := z.pcGuestOwner(ctx, q)
	if err != nil {
		return nil, errNoTurn
	}
	c, ok := parsePCExec(q.Params)
	if !ok || z.legacyV34 && station.EnvironmentQuery(c.Argv) {
		return nil, errNoTurn
	}
	// A miss must not boot another station in search of the project.
	var stage *pcStage
	if s := z.slots[n]; s != nil {
		stage = s.pcStageFor(t.id)
	}
	c, exp, ok := pcBindCheck(stage, c)
	if !ok {
		return nil, errNoTurn
	}
	view, err := z.manager.LocaleStatus(t.work)
	if err != nil {
		return nil, errNoTurn
	}
	run, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	s, err := z.prepareStation(run, n, proto.WorkspaceRegion{Timezone: view.Identity.Timezone, Locale: view.Identity.Locale})
	if err != nil || !s.vmEnabled || s.proxy != nil || c.Project != "" && s.pcStageFor(t.id) != stage {
		return nil, errNoTurn
	}
	defer func() { status := s.gateway.LocalStatus(); z.captureStation(t.work, n, &status) }()
	trace := new(labTask)
	if err = s.pcGuestReady(run, trace, true, true); err != nil {
		return nil, errNoTurn
	}
	var job proto.ActiveJob
	// A missing reply cannot prove that nothing was started. Do not resubmit.
	if err = s.call(trace, "exec", c, &job); err != nil || !pcToolID(job.ID) || job.Task != pcExecTask || job.State != "running" ||
		slices.ContainsFunc(s.toolJobs, func(r pcToolReceipt) bool { return r.job.ID == job.ID }) {
		return nil, errNoTurn
	}
	r := s.rememberPCReceipt(pcToolReceipt{turn: t.id, job: job, check: exp})
	if c.Bg {
		return checkJobLine("submitted", t, n, job, trace), nil
	}
	return s.collectCheck(run, t, n, "pc-exec", r, trace)
}

func (s *localSlot) rememberPCReceipt(r pcToolReceipt) *pcToolReceipt {
	if len(s.toolJobs) >= station.FixedHistory {
		i := s.oldestPCReceipt()
		s.toolJobs = slices.Delete(s.toolJobs, i, i+1)
	}
	s.toolJobs = append(s.toolJobs, r)
	return &s.toolJobs[len(s.toolJobs)-1]
}

// A background submission stays marked running until somebody asks. Probe
// candidates oldest first, using only this station's status channel. Never
// collect another turn's output or mix housekeeping into the caller's trace.
func (s *localSlot) oldestPCReceipt() int {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	unknown := -1
	for i := range s.toolJobs {
		r := &s.toolJobs[i]
		if r.liveCheck() {
			if err := s.checkStatus(ctx, new(labTask), r, "wait"); err != nil {
				if err == errPCNotFound {
					return i
				}
				if unknown < 0 {
					unknown = i
				}
				continue
			}
		}
		if !r.liveCheck() {
			return i
		}
	}
	// The guest caps running jobs well below the history size. Only a
	// failed status channel can leave us without a confirmed candidate.
	return max(0, unknown)
}

func (r pcToolReceipt) liveCheck() bool {
	return r.job.Task == pcExecTask && (r.job.State == "running" || r.job.State == "cancelling")
}

func checkJobLine(action string, t *zoneTurn, n int, job proto.ActiveJob, trace *labTask) row {
	out := pcReply(action, t.work, n, 0, pcExecLine(job))
	out["id"], out["job"], out["task"], out["state"] = t.id, job.ID, job.Task, job.State
	out["requests"], out["fixture"] = trace.Trace, true
	return out
}

func (s *localSlot) checkStatus(ctx context.Context, trace *labTask, r *pcToolReceipt, op string) error {
	if !s.vmEnabled || s.proxy != nil || r.job.Task != pcExecTask || !pcToolID(r.job.ID) ||
		(op != "wait" && op != "cancel") {
		return errNoTurn
	}
	var j proto.ActiveJob
	if err := s.nativeRequest(ctx, trace, op, station.TaskAction{ID: r.job.ID}, &j); err != nil {
		// The disposable guest rejects IDs already pruned from its own
		// completed history before forwarding wait. Other failures, including
		// rate limits and the gateway's policy refusal, are inconclusive.
		if op == "wait" && err.Error() == "disabled 此操作不属于本机离线验收" {
			return errPCNotFound
		}
		return errNoTurn
	}
	if j.ID != r.job.ID ||
		j.Task != pcExecTask || pcExecState(j.State) == "" || !r.liveCheck() && j.State != r.job.State {
		return errNoTurn
	}
	r.job = j
	return nil
}

func (s *localSlot) collectCheck(ctx context.Context, t *zoneTurn, n int, op string, r *pcToolReceipt, trace *labTask) (row, error) {
	if r.turn != t.id || r.job.Task != pcExecTask || !pcToolID(r.job.ID) {
		return nil, errNoTurn
	}
	if op == "pc-exec-cancel" {
		if s.checkStatus(ctx, trace, r, "cancel") != nil {
			return nil, errNoTurn
		}
		return checkJobLine(op, t, n, r.job, trace), nil
	}
	out, err := s.toolOutput(ctx, t, n, op, r.job, trace)
	if err != nil {
		return nil, err
	}
	return r.finishCheck(out)
}

func (r *pcToolReceipt) finishCheck(out row) (row, error) {
	state, ok := out["state"].(string)
	if !ok || pcExecState(state) == "" {
		return nil, errNoTurn
	}
	r.job.State = state
	// A cancelled pwd may already have written all or part of the private
	// directory to the log. Only a verified success can display its alias.
	if r.check.privateDir != "" && state != "done" {
		out["stdout"] = ""
	} else if r.check.verify && state == "done" {
		want := r.check.stdout
		if r.check.privateDir != "" {
			want = r.check.privateDir
		}
		if out["stdout"] != pcVisible(strings.ReplaceAll(want, "\t", "    ")) {
			return nil, errNoTurn
		}
		out["stdout"] = pcVisible(r.check.stdout)
	}
	out["action"] = "completed"
	return out, nil
}

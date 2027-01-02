package vmagent

import (
	"fmt"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

// nativeSummary projects an already published exit. Never poll the worker,
// read output, or turn an old row without an exit into a successful command.
func (j *LocalJobs) nativeSummary(job proto.ActiveJob) station.JobSummary {
	row := station.JobSummary{ActiveJob: job}
	if !finished(job.State) || j.history == nil {
		return row
	}
	e, err := j.history.agent.get(job.ID)
	if err != nil {
		return row
	}
	e.mu.Lock()
	exit := e.exit // immutable after publication by OutputHistory.Finish
	e.mu.Unlock()
	if exit == nil || exit.ID != job.ID {
		return row
	}
	row.Message = NativeExitMessage(*exit)
	return row
}

// NativeExitMessage formats only the numeric outcome and terminal reason
// from a confirmed exit. The assistant uses the same wording for jobs.
func NativeExitMessage(exit vmproto.ExecExit) string {
	var prefix string
	switch {
	case exit.Cancelled:
		prefix = "已取消，"
	case exit.TimedOut:
		prefix = "运行超时，"
	}
	return fmt.Sprintf("%s退出码 %d，用时 %d 毫秒", prefix, exit.Code, exit.DurationMs)
}

// Summaries follows the current job list, not the output log index. Capture
// rows and exits in one pass while local completion and pruning are excluded.
func (j *LocalJobs) Summaries() []station.JobSummary {
	j.mu.Lock()
	defer j.mu.Unlock()
	rows := make([]station.JobSummary, 0, len(j.order))
	for i := len(j.order) - 1; i >= 0; i-- {
		rows = append(rows, j.nativeSummary(j.jobs[j.order[i]].info))
	}
	return rows
}

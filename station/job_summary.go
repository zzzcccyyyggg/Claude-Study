package station

import "wscompute/proto"

// JobSummary is the jobs wire row. Unlike JobInfo, it cannot carry a task
// result, file metadata, preview, script output or command arguments.
// The active workload and pc jobs --json still use proto.ActiveJob alone.
type JobSummary struct {
	proto.ActiveJob
	Step    string `json:"step,omitempty"`
	Message string `json:"message,omitempty"`
}

type JobsReply struct {
	Jobs []JobSummary `json:"jobs"`
}

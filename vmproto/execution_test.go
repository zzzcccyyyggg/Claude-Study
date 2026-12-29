package vmproto

import (
	"strings"
	"testing"
)

func TestExecLimits(t *testing.T) {
	ok := ExecStart{ID: "job_1", Argv: []string{"echo", "", "--"}, Env: []string{"NAME=value=also", "_2="}, Dir: "/home/dev/项目/样例", TimeoutSec: 28800}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*ExecStart){
		func(q *ExecStart) { q.Dir = "/home/dev-old" }, func(q *ExecStart) { q.Dir = "/home/dev/../dev" },
		func(q *ExecStart) { q.TimeoutSec = -1 }, func(q *ExecStart) { q.TimeoutSec++ },
		func(q *ExecStart) { q.Argv = []string{""} }, func(q *ExecStart) { q.Argv = []string{"bad\x00"} },
		func(q *ExecStart) { q.Argv = []string{strings.Repeat("x", 512<<10)} },
		func(q *ExecStart) { q.Argv = make([]string, 4097); q.Argv[0] = "x" },
		func(q *ExecStart) { q.Env = []string{"X=x", "X=y"} }, func(q *ExecStart) { q.Env = []string{"X"} },
		func(q *ExecStart) { q.Env = []string{"HTTP_PROXY=bad"} }, func(q *ExecStart) { q.Env = []string{"X=" + strings.Repeat("x", 32769)} },
		func(q *ExecStart) { q.Env = []string{"3=x"} }, func(q *ExecStart) { q.ID = "bad/id" },
	} {
		q := ok
		change(&q)
		if q.Validate() == nil {
			t.Fatal("accepted invalid parameters")
		}
	}
	ok.Argv = []string{strings.Repeat("x", (512<<10)-1)}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
}

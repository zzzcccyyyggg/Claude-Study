package vmagent

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmproto"
)

func TestGuestEnvironmentQuery(t *testing.T) {
	t.Setenv("HOST_ONLY_SENTINEL", "not visible")
	t.Setenv("HTTP_PROXY", "http://host.invalid")
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	pins, err := vmproto.Catalog(runtime.GOARCH)
	if err != nil || len(pins) < 2 {
		t.Fatalf("pins %v", err)
	}
	ids := []string{pins[1].ID, pins[0].ID}
	if err = j.SeedToolReceipts(ids, []string{"example"}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	query := func(id string, argv, env []string, want int) string {
		t.Helper()
		q := vmproto.ExecStart{ID: id, Argv: argv, Env: env}
		guestCall(t, g, "exec.start", q, "")
		text, exit := readAll(t, j, id)
		if exit.Code != want {
			t.Fatalf("%s: exit %d", id, exit.Code)
		}
		return text
	}
	got := query("read-env", []string{"env"}, nil, 0)
	if !slices.IsSorted(strings.Split(strings.TrimSuffix(got, "\n"), "\n")) || strings.Contains(got, "host.invalid") ||
		strings.Contains(got, "HOST_ONLY_SENTINEL") || strings.Contains(got, "GOMAXPROCS=") || strings.Contains(got, "APT_CONFIG=") {
		t.Fatalf("unexpected host data or order %q", got)
	}
	for _, line := range []string{"LANG=zh_CN.UTF-8", "LANGUAGE=zh_CN:zh", "TZ=Asia/Shanghai", "HOME=/home/dev",
		"PATH=/opt/tools/" + strings.ReplaceAll(ids[0], "@", "-") + "/bin:/opt/tools/" + strings.ReplaceAll(ids[1], "@", "-") + "/bin:/usr/local/bin:/usr/bin:/bin", "HTTP_PROXY=" + ToolProxyURL} {
		if !strings.Contains("\n"+got, "\n"+line+"\n") {
			t.Fatalf("missing %s in %s", line, got)
		}
	}
	got = query("select-env", []string{"printenv", "LANGUAGE", "CUSTOM", "UNSET", "HOME", "CUSTOM", "PATH", "GOMAXPROCS"},
		[]string{"CUSTOM=a=b", "LC_MESSAGES=fr_CA.UTF-8", "HOME=/logical", "PATH=/logical/bin", "GOMAXPROCS=bad-guest-value"}, 1)
	if got != "fr_CA:fr\na=b\n/logical\na=b\n/logical/bin\nbad-guest-value\n" {
		t.Fatalf("requested keys %q", got)
	}
	if got = query("empty-env", []string{"printenv", "EMPTY"}, []string{"EMPTY="}, 0); got != "\n" {
		t.Fatalf("empty %q", got)
	}
	if got = query("absent-env", []string{"printenv", "HOST_ONLY_SENTINEL"}, nil, 1); got != "" {
		t.Fatal(got)
	}
	guestCall(t, g, "exec.start", vmproto.ExecStart{ID: "no-proxy", Argv: []string{"env"}, Env: []string{"HTTP_PROXY=x"}}, "bad_request")
	guestCall(t, g, "exec.start", vmproto.ExecStart{ID: "no-inject", Argv: []string{"echo", "ok"}, Env: []string{"MODE=1"}}, "unsupported")
	for _, argv := range [][]string{{"env", "echo", "x"}, {"env", "LANG=xx"}, {"printenv", "--help"}, {"printenv", "A=B"}} {
		guestCall(t, g, "exec.start", vmproto.ExecStart{ID: "not-exec", Argv: argv}, "unsupported")
	}
	q := vmproto.ExecStart{ID: "oversized", Argv: append([]string{"printenv"}, slices.Repeat([]string{"VALUE"}, 16)...), Env: []string{"VALUE=" + strings.Repeat("x", 32<<10)}}
	guestCall(t, g, "exec.start", q, "bad_request")
}

func TestEnvironmentFollowsConfiguredRegionOnStationRequest(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	request, err := vmproto.NewMsg("exec", 93, station.NativeCommand{Argv: []string{"printenv", "TZ", "LANG", "PATH"}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		reply, err := j.StationRequest(t.Context(), request, nil)
		var job proto.ActiveJob
		if err != nil || reply.T != "reply" || reply.Decode(&job) != nil {
			t.Fatal(reply, err)
		}
		if text, exit := readAll(t, j, job.ID); exit.Code != 0 || text != want+"\n/usr/local/bin:/usr/bin:/bin\n" {
			t.Fatal(text, exit)
		}
	}
	check("Asia/Shanghai\nzh_CN.UTF-8")
	next, _ := g.CurrentSetup()
	next.TZ = "America/Los_Angeles"
	next.Lang = "en_US.UTF-8"
	guestCall(t, g, "setup", next, "")
	check("America/Los_Angeles\nen_US.UTF-8")
}

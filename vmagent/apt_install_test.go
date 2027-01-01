package vmagent

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"wscompute/vmproto"
)

func TestAPTPackageStatus(t *testing.T) {
	src := "Package: jq\r\nArchitecture: amd64\r\nStatus: install ok installed\r\n\r\n" +
		"Package: jq\nArchitecture: arm64\nStatus: hold ok unpacked\n\n" +
		"Package: git\nArchitecture: all\nStatus: hold ok installed\n Description: more\n\n" +
		"Package: bad/name\nArchitecture: all\nStatus: install ok installed\n\n" +
		"Package: foreign\nStatus: install ok installed\n\n" +
		"Status: deinstall ok config-files\nArchitecture: all\nPackage: removed"
	for _, arch := range []string{"amd64", "arm64"} {
		items, err := aptPackageStatus(strings.NewReader(src), arch)
		if err != nil || len(items) != 3 || items["git"] != "hold ok installed" || items["removed"] != "deinstall ok config-files" ||
			(items["jq"] == "install ok installed") != (arch == "amd64") {
			t.Fatalf("%s %v %v", arch, items, err)
		}
	}
	if got, err := aptPackageStatus(strings.NewReader(src+"\n"+strings.Repeat("x", 4<<20)), "amd64"); err == nil || got != nil {
		t.Fatal("accepted truncated status")
	}
}

func TestAPTInstallSequence(t *testing.T) {
	for _, scenario := range []string{"ok", "already", "cancel", "update-error", "partial", "install-error", "verify-error", "status-error", "invalid", "duplicate", "limit"} {
		t.Run(scenario, func(t *testing.T) {
			root := aptTestRoot(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			packages := []string{"jq", "liba++", "git"}
			switch scenario {
			case "invalid":
				packages = []string{"-V"}
			case "duplicate":
				packages = []string{"jq", "jq"}
			case "limit":
				packages = slices.Repeat([]string{"git"}, 33)
			}
			problem := errors.New("synthetic APT error")
			reads := 0
			status := func() (map[string]string, error) {
				reads++
				if scenario == "status-error" || reads == 2 && scenario == "verify-error" {
					return nil, problem
				}
				items := map[string]string{"git": "hold ok installed"}
				if scenario == "already" || reads > 1 && scenario != "update-error" {
					items["jq"] = "install ok installed"
					if scenario != "partial" && scenario != "install-error" {
						items["liba++"] = "install ok installed"
					}
				}
				return items, nil
			}
			calls := 0
			config := ""
			cmd := func(call context.Context, args, env []string) error {
				calls++
				if call != ctx || len(env) != 5 {
					t.Fatalf("wrong context/env %v", env)
				}
				cfg := strings.TrimPrefix(env[0], "APT_CONFIG=")
				policy, err := RenderAPTPolicy(path.Dir(cfg))
				if err != nil || !slices.Equal(env, policy.Env) || calls > 1 && cfg != config {
					t.Fatalf("different policy %v %v", env, err)
				}
				config = cfg
				file := strings.TrimPrefix(cfg, APTPolicyRuntimeDir+"/")
				if b, e := root.ReadFile(file); e != nil || string(b) != policy.Config {
					t.Fatal("policy missing at invocation", e)
				}
				env[0] = "modified by test command"
				if calls == 1 {
					if !slices.Equal(args, []string{"update"}) {
						t.Fatal(args)
					}
					if scenario == "cancel" {
						cancel()
					}
					if scenario == "update-error" {
						return problem
					}
					return nil
				}
				want := []string{"install", "-y", "--no-install-recommends", "--no-remove", "--", "?exact-name(jq)", "?exact-name(liba++)"}
				if !slices.Equal(args, want) {
					t.Fatalf("args %v", args)
				}
				if scenario == "install-error" {
					return problem
				}
				return nil
			}
			err := installAPT(ctx, root, packages, status, cmd)
			if rows, e := fs.ReadDir(root.FS(), "."); e != nil || len(rows) > 0 {
				t.Fatal("policy left behind", rows, e)
			}
			if (scenario == "ok" || scenario == "already") != (err == nil) {
				t.Fatalf("status %v", err)
			}
			switch scenario {
			case "invalid", "limit", "duplicate":
				if reads != 0 || calls != 0 {
					t.Fatal("invalid request reached guest")
				}
			case "status-error", "already":
				if calls != 0 || reads != 1 {
					t.Fatal("unnecessary transaction")
				}
			case "cancel":
				if calls != 1 || reads != 1 || !errors.Is(err, context.Canceled) {
					t.Fatal("cancellation", err)
				}
			case "update-error":
				if calls != 1 || reads != 2 || !errors.Is(err, problem) {
					t.Fatal("update", err)
				}
			default:
				if calls != 2 || reads != 2 {
					t.Fatalf("calls=%d reads=%d", calls, reads)
				}
			}
			if scenario == "partial" || scenario == "install-error" {
				var failure *aptInstallError
				if !errors.As(err, &failure) || !slices.Equal(failure.installed, []string{"jq", "git"}) {
					t.Fatal("incorrect partial result", err)
				}
			}
		})
	}
}

type aptReceiptRunner struct {
	recordingToolRunner
	run func(context.Context, []string) error
}

func (r *aptReceiptRunner) InstallApt(ctx context.Context, names []string) error {
	return r.run(ctx, names)
}

func TestAPTPendingFailureRetryAndReopen(t *testing.T) {
	j := testJobs(t)
	g := j.AttachGuest()
	defer g.Close()
	configure(t, g)
	root, e := j.toolDir()
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	runner := &aptReceiptRunner{}
	j.SetToolchainRunner(runner)
	request := vmproto.ToolchainRequest{Op: "apt", Packages: []string{"jq", "git"}}
	runner.run = func(_ context.Context, names []string) error {
		records, e := readReceipts(root)
		if e != nil || !slices.Equal(records.Apt.Pending, []string{"git", "jq"}) || len(records.Apt.Packages) != 0 {
			t.Fatal("intent missing before run", records, e)
		}
		return &aptInstallError{errors.New("test error"), []string{"jq", "unrequested"}}
	}
	text, code := j.tools(request)
	if code != 1 || !strings.Contains(text, "安装失败") {
		t.Fatalf("first %q %d", text, code)
	}
	receipts, e := readReceipts(root)
	if e != nil || !slices.Equal(receipts.Apt.Packages, []string{"jq"}) || !slices.Equal(receipts.Apt.Pending, []string{"git"}) || receipts.Apt.Reason == "" {
		t.Fatal(receipts, e)
	}
	if got := guestCall(t, g, "toolchain.failures", nil, "").(vmproto.ToolchainFailures); !slices.Equal(got.Packages, []string{"git"}) || got.More {
		t.Fatal(got)
	}
	if !guestCall(t, g, "toolchain.pending", nil, "").(bool) {
		t.Fatal("lost pending request")
	}
	runner.run = func(_ context.Context, names []string) error {
		if !slices.Equal(names, []string{"git"}) {
			t.Fatal("unexpected retry", names)
		}
		return nil
	}
	if _, code = j.tools(request); code != 0 {
		t.Fatal("retry failed")
	}
	if guestCall(t, g, "toolchain.pending", nil, "").(bool) {
		t.Fatal("retry not acknowledged")
	}
	reopened, e := os.OpenRoot(root.Name())
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	records, e := readReceipts(reopened)
	if e != nil || !slices.Equal(records.Apt.Packages, []string{"git", "jq"}) || len(records.Apt.Pending)+len(records.Apt.Failed) != 0 || records.Apt.Reason != "" {
		t.Fatal(records, e)
	}
}

func TestAPTCancellationPreservesIntent(t *testing.T) {
	j := testJobs(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	runner := &aptReceiptRunner{run: func(context.Context, []string) error { cancel(); return nil }}
	q := vmproto.ToolchainRequest{Op: "apt", Packages: []string{"jq"}}
	text, code := j.toolsWithRunner(ctx, runner, q)
	if code == 0 || text != "工具链操作已取消" {
		t.Fatal(text, code)
	}
	state, err := j.readToolState()
	if err != nil || !slices.Equal(state.Apt.Pending, q.Packages) || len(state.Apt.Packages)+len(state.Apt.Failed) > 0 {
		t.Fatal(state, err)
	}
}

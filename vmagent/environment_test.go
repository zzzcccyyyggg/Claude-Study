package vmagent

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"wscompute/vmproto"
)

func TestBuildOfflineEnvironmentUsesFixedBaselineAndValidatedOverrides(t *testing.T) {
	got, err := BuildOfflineEnvironment(vmproto.ExecStart{ID: "env", Argv: []string{"true"}, Env: []string{"LANG=zh_CN.UTF-8", "APP_MODE=qa"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"APP_MODE=qa",
		"GOMAXPROCS=1",
		"HOME=/home/dev",
		"LANG=zh_CN.UTF-8",
		"PATH=/usr/sbin:/usr/bin:/sbin:/bin",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("environment=%v want=%v", got, want)
	}
}

func TestBuildOfflineEnvironmentRejectsProxyOverride(t *testing.T) {
	for _, item := range []string{"HTTP_PROXY=http://bad", "JAVA_TOOL_OPTIONS=-Dfoo=bar", "bad"} {
		_, err := BuildOfflineEnvironment(vmproto.ExecStart{ID: "env", Argv: []string{"true"}, Env: []string{item}})
		if err == nil {
			t.Fatalf("accepted unsafe environment %q", item)
		}
	}
}

func TestBuildRecoveredEnvironmentMatchesLiveFixedAssignments(t *testing.T) {
	got, err := BuildRecoveredEnvironment(vmproto.ExecStart{
		ID: "env", Argv: []string{"true"}, Env: []string{"APP_MODE=qa"},
	}, RecoveredEnvironmentOptions{Home: "/home/dev_lab", Path: "/bin", Lang: "zh_CN.UTF-8", Timezone: "Asia/Shanghai"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"APP_MODE=qa",
		"HOME=/home/dev_lab",
		"HTTP_PROXY=http://127.0.0.1:3128",
		"JAVA_TOOL_OPTIONS=-Dhttp.proxyHost=127.0.0.1 -Dhttp.proxyPort=3128 -Dhttps.proxyHost=127.0.0.1 -Dhttps.proxyPort=3128 -Dhttp.nonProxyHosts=localhost|127.*|[::1] -Djava.net.useSystemProxies=false",
		"LANG=zh_CN.UTF-8",
		"LANGUAGE=zh_CN:zh",
		"LOGNAME=dev",
		"NO_PROXY=localhost,127.0.0.1,::1",
		"PATH=/bin",
		"SHELL=/bin/bash",
		"TERM=dumb",
		"TZ=Asia/Shanghai",
		"USER=dev",
		"HTTPS_PROXY=http://127.0.0.1:3128",
		"http_proxy=http://127.0.0.1:3128",
		"https_proxy=http://127.0.0.1:3128",
		"no_proxy=localhost,127.0.0.1,::1",
	}
	// The helper sorts complete assignments for deterministic process construction.
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("environment=%v want=%v", got, want)
	}
}

func TestBuildRecoveredEnvironmentDefaultsAndRejectsInvalidOptions(t *testing.T) {
	toolGlob := filepath.Join(t.TempDir(), "*", "bin")
	got, err := BuildRecoveredEnvironment(vmproto.ExecStart{ID: "env", Argv: []string{"true"}}, RecoveredEnvironmentOptions{ToolGlob: toolGlob})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"HOME=/home/dev", "LANG=C.UTF-8", "PATH=/usr/local/bin:/usr/bin:/bin", "TZ=America/Los_Angeles"} {
		if !slices.Contains(got, want) {
			t.Fatalf("default environment missing %q in %v", want, got)
		}
	}
	if _, err := BuildRecoveredEnvironment(vmproto.ExecStart{ID: "env", Argv: []string{"true"}}, RecoveredEnvironmentOptions{Lang: "bad\x00lang"}); err == nil {
		t.Fatal("accepted NUL in recovered environment options")
	}
}

func TestRecoveredToolPathSortsToolBinsAndAppendsSystemBins(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"zulu", "alpha", "middle"} {
		if err := os.MkdirAll(filepath.Join(root, name, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got, err := RecoveredToolPath(filepath.Join(root, "*", "bin"))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.ToSlash(filepath.Join(root, "alpha", "bin")) + ":" +
		filepath.ToSlash(filepath.Join(root, "middle", "bin")) + ":" +
		filepath.ToSlash(filepath.Join(root, "zulu", "bin")) + ":/usr/local/bin:/usr/bin:/bin"
	if got != want {
		t.Fatalf("tool path=%q want=%q", got, want)
	}
}

func TestRecoveredToolPathRejectsInvalidGlob(t *testing.T) {
	for _, glob := range []string{"relative/*/bin", "/tmp/\x00/bin", "/tmp/["} {
		if _, err := RecoveredToolPath(glob); err == nil {
			t.Fatalf("accepted invalid tool glob %q", glob)
		}
	}
}

func TestBuildRecoveredEnvironmentDerivesLanguageFallback(t *testing.T) {
	got, err := BuildRecoveredEnvironment(vmproto.ExecStart{
		ID: "env", Argv: []string{"true"}, Env: []string{"LC_MESSAGES=fr_CA.UTF-8", "LANG=zh_CN.UTF-8"},
	}, RecoveredEnvironmentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "LANGUAGE=fr_CA:fr") {
		t.Fatalf("missing derived LANGUAGE in %v", got)
	}
	got, err = BuildRecoveredEnvironment(vmproto.ExecStart{ID: "env", Argv: []string{"true"}}, RecoveredEnvironmentOptions{Lang: "C.UTF-8"})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range got {
		if strings.HasPrefix(item, "LANGUAGE=") {
			t.Fatalf("C locale unexpectedly produced LANGUAGE: %v", got)
		}
	}
}

func TestRecoveredExecEnvironmentUsesRequestAndFirstNonemptyLocale(t *testing.T) {
	options := RecoveredEnvironmentOptions{Path: "/bin", Lang: "de_DE.UTF-8"}
	for _, tc := range []struct {
		env  []string
		want string
	}{
		{[]string{"LANG=fr_CA.UTF-8"}, "LANGUAGE=fr_CA:fr"},
		{[]string{"LC_ALL=", "LC_MESSAGES=es_AR.UTF-8"}, "LANGUAGE=es_AR:es"},
		{[]string{"LC_ALL=fr_FR.UTF-8", "LC_MESSAGES=en_US.UTF-8"}, "LANGUAGE=fr_FR:fr"},
		{[]string{"LC_ALL=C.UTF-8", "LC_MESSAGES=zh_TW.UTF-8"}, ""},
		{[]string{"LC_MESSAGES=C"}, ""},
		{[]string{"LC_ALL=", "LC_MESSAGES=", "LANG="}, ""},
		{[]string{"LANGUAGE="}, "LANGUAGE="},
		{[]string{"LANGUAGE=pt:es", "LC_ALL=C"}, "LANGUAGE=pt:es"},
		{[]string{"LC_ALL=POSIX"}, "LANGUAGE=POSIX:POSIX"},
	} {
		got, err := BuildRecoveredEnvironment(vmproto.ExecStart{ID: "locale", Argv: []string{"true"}, Env: tc.env}, options)
		if err != nil {
			t.Fatal(err)
		}
		var actual string
		for _, x := range got {
			if strings.HasPrefix(x, "LANGUAGE=") {
				actual = x
			}
		}
		if actual != tc.want {
			t.Errorf("env=%v: %q want %q", tc.env, actual, tc.want)
		}
	}
	request := []string{"A=value=tail", "A0=earlier", "HOME=/home/dev/child", "TZ=UTC", "TERM=vt100", "PATH=/custom/bin", "SHELL=/bin/sh", "USER=qa", "LOGNAME=qa"}
	q := vmproto.ExecStart{ID: "vars", Argv: []string{"true"}, Env: request}
	got, err := BuildRecoveredEnvironment(q, options)
	if err != nil {
		t.Fatal(err)
	}
	if !sort.StringsAreSorted(got) {
		t.Fatalf("unsorted assignments: %v", got)
	}
	for _, assignment := range request {
		if !slices.Contains(got, assignment) {
			t.Errorf("missing override %q", assignment)
		}
	}
	for _, key := range []string{"HTTP_PROXY", "https_proxy", "all_proxy", "NO_PROXY", "JAVA_TOOL_OPTIONS"} {
		q.Env = []string{key + "=bad"}
		if _, err := BuildRecoveredEnvironment(q, options); err == nil {
			t.Errorf("reserved %s accepted", key)
		}
	}
}

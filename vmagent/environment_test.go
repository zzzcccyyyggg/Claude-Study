package vmagent

import (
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
		ID: "env", Argv: []string{"true"}, Env: []string{"APP_MODE=qa", "LANG=ignored"},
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
	// The helper sorts keys for deterministic process construction.
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("environment=%v want=%v", got, want)
	}
}

func TestBuildRecoveredEnvironmentDefaultsAndRejectsInvalidOptions(t *testing.T) {
	got, err := BuildRecoveredEnvironment(vmproto.ExecStart{ID: "env", Argv: []string{"true"}}, RecoveredEnvironmentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"HOME=/home/dev", "LANG=C.UTF-8", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "TZ=America/Los_Angeles"} {
		if !slices.Contains(got, want) {
			t.Fatalf("default environment missing %q in %v", want, got)
		}
	}
	if _, err := BuildRecoveredEnvironment(vmproto.ExecStart{ID: "env", Argv: []string{"true"}}, RecoveredEnvironmentOptions{Lang: "bad\x00lang"}); err == nil {
		t.Fatal("accepted NUL in recovered environment options")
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

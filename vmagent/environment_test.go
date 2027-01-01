package vmagent

import (
	"reflect"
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

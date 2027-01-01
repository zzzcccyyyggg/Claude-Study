package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"wscompute/internal/recoveredstation/fence"
	"wscompute/internal/recoveredstation/proto"
)

func TestD30Policy(t *testing.T) {
	ctx := context.Background()
	s := station{dir: t.TempDir(), root: t.TempDir(), tiers: []string{"task", "native"}, limit: 40960}
	u := uploadStore{items: make(map[string]*upload)}
	run := func(body string, ok bool) {
		r := s.handle(ctx, proto.Frame{T: "rpc", Body: json.RawMessage(body)}, &u)
		if (r.T == "reply") != ok {
			t.Fatalf("%s: %s %s", body, r.T, r.Body)
		}
	}
	for _, op := range []string{"native", "script", "job.start", "job.logs", "job.list", "cmd"} {
		run(`{"op":"`+op+`","lang":"python","script":"synthetic-sensitive","command":"synthetic-sensitive","path":"synthetic-sensitive"}`, false)
	}
	run(`{"op":"write","path":"in.txt","truncate":true,"data":"YWJj","eof":true}`, true)
	run(`{"op":"read","path":"in.txt"}`, true)
	run(`{"op":"task","name":"hash","args":["in.txt"]}`, true)
	for _, name := range []string{"du", "sysinfo", "find"} {
		args := "[]"
		if name == "find" {
			args = `["in"]`
		}
		run(`{"op":"task","name":"`+name+`","args":`+args+`}`, true)
	}
	cred := filepath.Join(s.dir, "synthetic-sensitive")
	if err := os.WriteFile(cred, []byte("fake-key"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{cred, "../synthetic-sensitive", "in.txt:secret"} {
		b, _ := json.Marshal(path)
		run(`{"op":"read","path":`+string(b)+`}`, false)
		run(`{"op":"write","truncate":true,"data":"YQ==","eof":true,"path":`+string(b)+`}`, false)
	}
	b, e := os.ReadFile(cred)
	if e != nil || string(b) != "fake-key" {
		t.Fatal("credential changed")
	}
	b, e = os.ReadFile(filepath.Join(s.dir, "audit-ai.jsonl"))
	if e != nil || strings.Contains(string(b), "synthetic-sensitive") {
		t.Fatal("audit exposure")
	}
	s.paused.Store(true)
	run(`{"op":"task","name":"du"}`, false)
	for _, tier := range []string{"native", "task,script", "task,native"} {
		if runStation(ctx, s.dir, []string{"--root", s.root, "--tiers", tier}) == nil {
			t.Fatal(tier)
		}
	}
}
func TestD30Quota(t *testing.T) {
	s := station{root: t.TempDir(), limit: 1}
	if e := os.WriteFile(filepath.Join(s.root, "full"), make([]byte, fence.MiB), 0600); e != nil {
		t.Fatal(e)
	}
	_, e := s.write(context.Background(), &uploadStore{items: make(map[string]*upload)}, proto.WriteChunk{Path: "more", Truncate: true, EOF: true, Data: []byte{1}})
	if x, ok := e.(rpcFailure); !ok || x.code != "disk_limit" {
		t.Fatal(e)
	}
}
func TestD30NoNetworkOverride(t *testing.T) {
	src := "synthetic"
	for _, lang := range []string{"python", "node", "powershell"} {
		if _, e := scriptSetup(operation{Lang: lang, Script: &src, UKNet: true}); e == nil {
			t.Fatal(lang)
		}
	}
}

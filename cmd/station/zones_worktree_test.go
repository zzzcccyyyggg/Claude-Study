package main

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"wscompute/orca"
)

func checkAssistantTarget(t *testing.T, f *collectionFlow, work, selector, source string) {
	t.Helper()
	q := zoneInput{Op: "assistant-status", Mode: "target"}
	want := row{"action": q.Op, "mode": "target", "worktree": selector, "workspace": work, "source": source}
	if got := f.send(q, q.Op); !reflect.DeepEqual(want, got) {
		t.Fatalf("target: %v, want %v", got, want)
	}
}

func TestAssistantTargetCustomAccount(t *testing.T) {
	f := collectionStart(t, true)
	query := zoneInput{Op: "assistant-status", Mode: "target"}
	f.reject(query)
	f.create(`{"name":"工作区","user":"dev_lab","cpus":1,"memoryMB":2048}`, "ws01")
	f.create(`{"name":"通信区","role":"comm","user":"link_lab","target":"ws01"}`, "ws02")
	before := len(f.z.history.Events)
	checkAssistantTarget(t, f, "ws01", "path:/home/dev_lab", "target-home")
	if before != len(f.z.history.Events) || f.z.assistantHost != nil {
		t.Fatal("query created an event or a process")
	}
	f.reject(zoneInput{Op: query.Op, Mode: query.Mode, ID: "ws01"})
	f.reject(zoneInput{Op: "assistant", Mode: "target", Assistant: &assistantInput{}})
	f.reject(zoneInput{Op: query.Op, Mode: "target", Assistant: &assistantInput{}})
	f.z.processes = true
	id := f.send(assistMessage("custom", "核对工作目录"), "forward")["id"].(string)
	start := f.send(assistCommand(id, ""), "assistant")
	if start["next"] != "wait" || f.z.assistantHost.stats.Sends != 1 {
		t.Fatal(start)
	}
	for _, backup := range []bool{false, true} {
		g := hostCycle(t, f, backup)
		g.z.processes = true
		checkAssistantTarget(t, g, "ws01", "path:/home/dev_lab", "target-home")
		end := g.send(assistCommand(id, "已核对"), "assistant")
		if end["next"] != "completed" || end["handle"] != start["handle"] || g.z.assistantHost.stats.Recovered != 1 || g.z.assistantHost.stats.Sends != 0 {
			t.Fatal(end)
		}
	}
	f.panel("POST", "/ws02/orcalink", `{"on":false}`, 200)
	f.reject(query)
	f.panel("POST", "/ws02/stop", "", 200)
	f.create(`{"name":"另一个工作区","user":"second","cpus":1,"memoryMB":2048}`, "ws03")
	f.create(`{"name":"另一个通信区","role":"comm","target":"ws03"}`, "ws04")
	checkAssistantTarget(t, f, "ws03", "path:/home/second", "target-home")
	f.restart()
	checkAssistantTarget(t, f, "ws03", "path:/home/second", "target-home")
}

func TestAssistantTargetScope(t *testing.T) {
	f := collectionStart(t, false)
	checkAssistantTarget(t, f, "ws01", "path:/home/ws01", "workspace")
	f.z.history = nil
	c := new(localOrcaTest)
	if err := f.z.bindOrcaAt(t.Context(), c, "name:本地 示例"); err != nil {
		t.Fatal(err)
	}
	checkAssistantTarget(t, f, "ws01", "name:本地 示例", "worktree")
	f.z.allocation++
	f.reject(zoneInput{Op: "assistant-status", Mode: "target"})
	if len(c.calls) != 0 {
		t.Fatal(c.calls)
	}
}

func TestAssistantTargetStartup(t *testing.T) {
	for _, args := range [][]string{
		{"-worktree", ""}, {"-worktree"}, {"-target-home", ""}, {"-target-home", "/tmp/alpha"},
		{"-target-home", "/home/alpha\n"}, {"-target-home", "/home/ws01", "-target-home", "/home/beta"},
		{"-worktree", "branch:a", "-worktree", "name:b"}, {"-target-home", "/home/ws01/sub"},
		{"-worktree", "name:a\nb"}, {"-worktree", "path:relative"}, {"-path", "/home/alice"},
	} {
		if _, e := parseOrcaOptions(args); e == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	for _, u := range []string{"root", "ws02", "ws01f"} {
		if _, err := newZonesForUser(false, u); err == nil {
			t.Fatal("reserved work account", u)
		}
	}
	cfg, e := parseOrcaOptions([]string{"-worktree", "branch:task/a", "-target-home", "/home/alpha"})
	if e != nil || cfg.user != "alpha" || cfg.worktree != "branch:task/a" {
		t.Fatal(cfg, e)
	}
	z, e := newZonesForUser(false, cfg.user)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(z.close)
	files, e := z.manager.NativeControl(z.comm)
	if e != nil || string(files["target-home"]) != "/home/alpha\n" {
		t.Fatal(e)
	}
	checkAssistantTarget(t, &collectionFlow{t, z}, "ws01", "path:/home/alpha", "target-home")
	if e = z.bindOrcaAt(t.Context(), new(localOrcaTest), cfg.worktree); e != nil {
		t.Fatal(e)
	}
	checkAssistantTarget(t, &collectionFlow{t, z}, "ws01", "branch:task/a", "worktree")
}

type changedOrcaPath struct {
	localOrcaTest
	path string
}

func (c *changedOrcaPath) Call(ctx context.Context, p orca.Receipt, n orca.Transition, cmd string) (orca.Frame, error) {
	f, e := c.localOrcaTest.Call(ctx, p, n, cmd)
	if n.Next == "list" {
		f.Envelope = []byte(strings.ReplaceAll(string(f.Envelope), `"handle":`, `"worktreePath":"`+c.path+`","handle":`))
	}
	return f, e
}

func TestLocalOrcaModelCloseChecksWorktree(t *testing.T) {
	for _, selector := range []string{"path:/projects/alpha", "name:测试", "branch:feat/one"} {
		f := collectionStart(t, false)
		f.z.history = nil
		c := &changedOrcaPath{path: "/projects/alpha"}
		if e := f.z.bindOrcaAt(t.Context(), c, selector); e != nil {
			t.Fatal(e)
		}
		for _, name := range []string{"first", "second"} {
			id := f.send(assistMessage(name, "交给同一个助手"), "forward")["id"].(string)
			if r := f.send(assistCommand(id, ""), "assistant"); r["next"] != "wait" {
				t.Fatal(r)
			}
			if r := f.send(assistCommand(id, ""), "assistant"); r["next"] != "completed" {
				t.Fatal(r)
			}
			f.confirm(f.send(zoneInput{Op: "dispatch-peek"}, "outbox"))
		}
		c.path = "/projects/different"
		prior := len(c.calls)
		f.send(assistMessage("change", "/模型 Demo-A HIGH"), "reply")
		if !reflect.DeepEqual(c.calls[prior:], []string{"list"}) {
			t.Fatal(selector, c.calls[prior:])
		}
	}
}

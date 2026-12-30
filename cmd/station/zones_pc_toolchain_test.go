package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"wscompute/gate"
	"wscompute/proto"
	"wscompute/vmproto"
)

func TestAssistantToolchainJobScope(t *testing.T) {
	f := vmRouteFlow(t, true)
	f.send(zoneInput{Op: "station-mode", Mode: "multi"}, "station-mode")
	first := assistantVMSent(f, "first", "主控", "one", 0)
	other := assistantVMSent(f, "other", "乙方", "two", 0)
	call := func(argv ...string) row {
		return f.send(pcObservation(first, append([]string{"--站", "2", "toolchain"}, argv...)...), "pc-toolchain")
	}
	jobs := func(turn row) []proto.ActiveJob {
		t.Helper()
		return f.send(pcObservation(turn, "--站", "2", "jobs"), "jobs")["jobs"].([]proto.ActiveJob)
	}
	fail := call("apt", "jq", "sqlite3")
	if fail["state"] != "failed" || fail["exit_code"] != 1 || fail["stdout"] != "离线环境缺少系统包，未安装 sqlite3" ||
		!slices.Equal(fail["requests"].([]string), []string{"status", "vm.ensure", "status", "toolchain", "exec.read"}) {
		t.Fatal(fail)
	}
	r := call("list")
	id := r["job"].(string)
	if !strings.Contains(r["stdout"].(string), "go@1.26  已安装 1.26.11") || !strings.HasPrefix(r["stderr"].(string), id+"  虚拟机工具链  已完成\n") {
		t.Fatal(r)
	}
	for _, name := range []string{"node@24", "python@3.10", "python@3.13"} {
		rejected := call("add", name)
		if rejected["job"] != nil || rejected["state"] != "rejected" || rejected["stderr"] != "invalid toolchain request" ||
			!slices.Equal(rejected["requests"].([]string), []string{"status", "toolchain"}) {
			t.Fatal(rejected)
		}
	}
	if v := jobs(first); len(v) != 2 || v[0].ID != id || v[1].ID != fail["job"] || len(jobs(other)) != 0 {
		t.Fatal(v)
	}
	if v := f.send(zoneInput{Op: "jobs", Slot: 2}, "jobs"); len(v["jobs"].([]proto.ActiveJob)) != 0 {
		t.Fatal("unattributed tool jobs", v)
	}
	f.reject(pcObservation(first, "cancel", id))
	f.reject(pcObservation(other, "wait", id))
	f.reject(pcObservation(other, "--站", "2", "vm", "stop"))
	wait := pcObservation(first, "wait", id)
	for _, q := range []zoneInput{wait, pcObservation(first, "wait", fail["job"].(string))} {
		got := f.send(q, "pc-tool-wait")
		orig := r
		if got["job"] != id {
			orig = fail
		}
		if got["slot"] != 2 || got["stdout"] != orig["stdout"] || got["exit_code"] != orig["exit_code"] || !slices.Equal(got["requests"].([]string), []string{"exec.read"}) || strings.Contains(got["stderr"].(string), pcToolTask) {
			t.Fatal(got)
		}
	}
	if len(f.z.slots) != 1 || f.z.slots[1] != nil {
		t.Fatal("wait booted a different station")
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(wait)
	f.reject(pcObservation(first, "--站", "2", "jobs"))
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.send(pcObservation(first, "--站", "2", "vm", "stop"), "pc-vm-stop")
	f.reject(wait)
	if f.z.slots[2].gateway.LocalStatus().VMState != "off" {
		t.Fatal("wait woke guest")
	}
	call("list")
	if f.send(wait, "pc-tool-wait")["stdout"] != r["stdout"] {
		t.Fatal("old result lost after power cycle")
	}
}

func TestAssistantToolchainAuthorization(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		f := vmRouteFlow(t, enabled)
		v := f.send(assistMessage("question", "@codex 看一下虚拟机的工具链"), "forward")
		sent := f.send(assistCommand(v["id"].(string), ""), "assistant")
		for _, op := range []string{"pc-toolchain", "pc-tool-wait"} {
			f.reject(zoneInput{Op: op, ID: v["id"].(string), Params: []string{"list"}})
		}
		for _, a := range [][]string{{}, {"list", "--json"}, {"rm", "a@1"}, {"add", "go@1.26", "--yes"}, {"apt", "jq", "jq"}, {"apt", "--组", "基础", "bc"}, {"owner-apt-remove", "jq"}} {
			f.reject(pcObservation(sent, append([]string{"toolchain"}, a...)...))
		}
		if len(f.z.slots) != 0 {
			t.Fatal("malformed command opened a worker")
		}
		q := pcObservation(sent, "toolchain", "list")
		if !enabled {
			f.reject(q)
			continue
		}
		f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task"]}`, 200)
		f.reject(q)
		if len(f.z.slots) != 0 {
			t.Fatal("revoked command opened a worker")
		}
		f.panel("POST", "/ws01/compute/tiers", `{"tiers":["task","native"]}`, 200)
		got := f.send(q, "pc-toolchain")
		if got["fixture"] != true || got["state"] != "done" || got["exit_code"] != 0 {
			t.Fatal(got)
		}
	}
}

func TestPCToolchainSyntax(t *testing.T) {
	for _, id := range []string{"go@1", "python@0000.0.0001", "gradle@9999.9999.9999", "node@24"} {
		if q, err := pcToolRequest([]string{"rm", id}); err != nil || q.Tool != id || q.SHA256 != "" {
			t.Fatal(id, q, err)
		}
	}
	for _, id := range []string{"rust@1", "go@-1", "go@1.0.", "java@10000", "java@１", "java@1.2.3.4"} {
		if _, err := pcToolRequest([]string{"rm", id}); err == nil {
			t.Fatal(id)
		}
	}
	names := []string{"apt", "g++", strings.Repeat("a", 128)}
	for len(names) < 33 {
		names = append(names, fmt.Sprintf("pkg%d", len(names)))
	}
	q, err := pcToolRequest(names)
	if err != nil || len(q.Packages) != 32 || !slices.Equal(q.Packages, names[1:]) {
		t.Fatal(q, err)
	}
	for _, args := range [][]string{append(names, "extra"), {"apt", "a"}, {"apt", "UP"}, {"apt", "n=3"}, {"apt", "--help"}, {"apt", strings.Repeat("x", 129)}} {
		if _, err = pcToolRequest(args); err == nil {
			t.Fatal(args)
		}
	}
}

func TestPCToolchainNativeRetry(t *testing.T) {
	for _, e := range []error{nil, gate.ErrLocalBusy, errors.New("每秒请求过多，请稍后再试")} {
		n := 0
		if got := pcNativeRetry(t.Context(), func() error { n++; return e }); got != e || n != 1 {
			t.Fatal(got, n)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n := 0
	if got := pcNativeRetry(ctx, func() error { n++; cancel(); return errPCRate }); got != context.Canceled || n != 1 {
		t.Fatal(got, n)
	}
	n = 0
	if got := pcNativeRetry(t.Context(), func() error {
		n++
		if n == 1 {
			return errPCRate
		}
		return nil
	}); got != nil || n != 2 {
		t.Fatal(got, n)
	}
}

func TestPCToolchainReadPages(t *testing.T) {
	read := func(state string, pages ...string) (row, error) {
		i := 0
		return pcReadToolOutput(&zoneTurn{work: "w", id: "turn"}, 1, "pc-toolchain", proto.ActiveJob{ID: "vm-job", Task: pcToolTask, State: state}, new(labTask), func(q vmproto.ExecRead, out *pcReadOutput) error {
			if i >= len(pages) || q.ID != "vm-job" || q.Max != 256<<10 || q.WaitMs != 10000 {
				t.Fatal(q, i)
			}
			err := json.Unmarshal([]byte(pages[i]), out)
			i++
			return err
		})
	}
	// Split the first UTF-8 character across frames. A rotation discards an
	// unfinished character, and output after the gap is decoded independently.
	const end = `"done":true,"exit":{"id":"vm-job","code":0,"durationMs":1250}}`
	got, err := read("done", `{"offset":0,"next":2,"data":"5L0="}`, `{"offset":2,"next":4,"data":"oAk="}`, `{"offset":4,"next":6,"data":"5L0="}`, `{"offset":8,"next":11,"data":"QQEK",`+end)
	if err != nil || got["stdout"] != "你    A?" || !strings.Contains(got["stderr"].(string), "较早的 2 字节输出已轮换\n任务 vm-job 退出码 0，用时 1.25 秒") {
		t.Fatal(got, err)
	}
	for _, p := range []string{`{"offset":-1,"next":4,` + end, `{"next":0,` + end, `{"offset":0,"next":262145,` + end, `{"offset":0,"next":0,"data":"QQ==",` + end,
		`{"offset":0,"next":0,"done":true}`, `{"offset":0,"next":0,"done":true,"exit":{"id":"vm-job","durationMs":1}}`, `{"offset":0,"next":0,"done":true,"exit":{"id":"vm-wrong","code":0,"durationMs":1}}`} {
		if _, e := read("done", p); e == nil {
			t.Fatal(p)
		}
	}
	got, err = read("failed", `{"offset":0,"next":0,"done":true,"exit":{"id":"vm-job","code":-1,"timedOut":true,"durationMs":8}}`)
	if err != nil || got["exit_code"] != 1 || !strings.Contains(got["stderr"].(string), "（超时）") {
		t.Fatal(got, err)
	}
}

func TestAssistantToolchainWithFixedJob(t *testing.T) {
	f := vmRouteFlow(t, true)
	sent := assistantVMSent(f, "mixed", "主控", "check me", 0)
	r := f.send(pcObservation(sent, "toolchain", "list"), "pc-toolchain")
	id := r["job"].(string)
	fixed := f.send(pcObservation(sent, "run", "文件校验", nativeInput+"同名.txt", "--bg"), "submitted")["job"].(string)
	for _, finished := range []bool{false, true} {
		if finished {
			f.send(pcObservation(sent, "wait", fixed), "completed")
		}
		rows := f.send(pcObservation(sent, "jobs"), "jobs")["jobs"].([]proto.ActiveJob)
		if len(rows) != 2 || rows[0].ID != fixed || rows[1].ID != id {
			t.Fatal(finished, rows)
		}
		got := f.send(pcObservation(sent, "wait", id), "pc-tool-wait")
		if got["stdout"] != r["stdout"] || !slices.Equal(got["requests"].([]string), []string{"exec.read"}) {
			t.Fatal(got)
		}
		f.reject(pcObservation(sent, "toolchain", "rm", "go@1.26"))
	}
}

func TestPCToolchainStrictWireTypes(t *testing.T) {
	for _, body := range []string{
		`{"data":null}`, `{"data":[65]}`, `{"data":"$"}`, `{"data":"QQ==\n"}`,
		`{"done":null}`, `{"done":1}`, `{"exit":{"timedOut":null}}`, `{"exit":{"cancelled":null}}`,
	} {
		if json.Unmarshal([]byte(body), new(pcReadOutput)) == nil {
			t.Fatal(body)
		}
	}
}

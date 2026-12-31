package orca

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// The fixture is a temporary copy of this test executable. It never opens
// a terminal and never starts another program.
func TestMain(m *testing.M) {
	base := filepath.Base(os.Args[0])
	if len(os.Args) >= 3 && os.Args[1] == "terminal" && (base == "orca" || base == "orca.exe") {
		os.Exit(fakeCLI())
	}
	os.Exit(m.Run())
}

func fakeCLI() int {
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if runtime.GOOS != "windows" || !strings.EqualFold(key, "SYSTEMROOT") {
			return 3
		}
	}
	fixture, err := os.ReadFile("fixture-mode")
	if err != nil {
		return 4
	}
	if n, err := os.Stdin.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		return 2
	}
	fmt.Fprint(os.Stderr, "synthetic diagnostic not part of stdout")
	switch mode := string(fixture); mode {
	case "echo":
		json.NewEncoder(os.Stdout).Encode(map[string]any{"ok": true, "args": os.Args[1:]})
		return 7
	case "workflow":
		result := map[string]string{"list": agentList, "read": agentBefore, "wait": agentIdle, "send": agentSent}
		fmt.Printf("{\"ok\":true,\"result\":%s}", result[os.Args[2]])
	case "interrupt":
		want := []string{"terminal", "send", "--terminal", "term_A", "--text", "\x1b", "--environment", "ws01", "--json"}
		if !slices.Equal(os.Args[1:], want) {
			fmt.Print("{\"ok\":true,\"result\":{\"send\":{\"accepted\":false}}}")
			return 0
		}
		fmt.Print("{\"ok\":true,\"result\":{\"send\":{\"accepted\":true}}}")
	case "retry":
		fmt.Print("{\"ok\":false,\"error\":{\"code\":\"runtime_timeout\",\"data\":{\"orchestrationRequestId\":\"new-id\"}}}")
		return 9
	case "sleep":
		fmt.Print("{\"ok\":true}")
		time.Sleep(30 * time.Second)
	case "limit", "excess":
		const raw = "{\"ok\":true}"
		fmt.Print(raw, strings.Repeat(" ", (2<<20)-len(raw)))
		if mode == "excess" {
			fmt.Print(" ")
			time.Sleep(30 * time.Second)
		}
	case "empty":
		return 8
	default:
		fmt.Print(mode)
	}
	return 0
}

func cliReceipt() Receipt {
	return Receipt{Workspace: "ws01", Agent: "codex", Sender: "ext-codex", Text: "--option 'quoted' \"中文\"\n@data/one\t$(demo) & | @甲"}
}

func cliImage(t *testing.T) (string, *CLIProcess) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "local fixture 测试")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	base := "orca"
	if runtime.GOOS == "windows" {
		base += ".exe"
	}
	path := filepath.Join(root, base)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := NewCLIProcess(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUDY_FAKE_ORCA_PARENT_SECRET", "synthetic")
	setCLIFixture(t, c, "echo")
	return path, c
}

func setCLIFixture(t *testing.T, c *CLIProcess, mode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(filepath.Dir(c.path), "fixture-mode"), []byte(mode), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCLIProcessArgs(t *testing.T) {
	_, c := cliImage(t)
	r := cliReceipt()
	const command = "codex -m example -c model_reasoning_effort=medium"
	for _, need := range []Transition{
		{Next: "create"}, {Next: "relist"}, {Next: "before", Handle: "term_1"},
		{Next: "send", Handle: "term_1", Retry: "编号 'two words'"},
		{Next: "wait", Handle: "term_1"}, {Next: "after", Handle: "term_1"},
		{Next: "probe", Handle: "term_1"}, {Next: "probe-idle", Handle: "term_1"},
		{Next: "close", Handle: "term_1"},
	} {
		plan, err := CLIPlanFor(r, need, command)
		if err != nil {
			t.Fatal(err)
		}
		frame, err := c.Call(t.Context(), r, need, command)
		var result struct{ Args []string }
		if err != nil || frame.Kind != need.Next || frame.Mode != "" || frame.Handle != need.Handle || frame.Retry != need.Retry ||
			json.Unmarshal(frame.Envelope, &result) != nil || !slices.Equal(result.Args, plan.Args[1:]) {
			t.Fatalf("%s: argv or frame mismatch, error %v", need.Next, err)
		}
	}
	for _, tc := range []struct {
		need Transition
		cmd  string
		want error
	}{
		{Transition{Next: "open"}, "", ErrInvalid},
		{Transition{Next: "list", Delay: 1}, "", ErrNotReady},
		{Transition{Next: "send", Handle: "not-a-handle"}, "", ErrInvalid},
		{Transition{Next: "create"}, "codex ; untrusted", ErrInvalid},
	} {
		f, e := c.Call(t.Context(), r, tc.need, tc.cmd)
		if e != tc.want || f.Kind != "" || f.Envelope != nil {
			t.Fatal("invalid request reached the process")
		}
	}
}

func TestCLIProcessBackend(t *testing.T) {
	_, c := cliImage(t)
	h := &backendHarness{t: t, now: time.Unix(12345, 0)}
	h.q = NewWithClock(func() time.Time { return h.now })
	r, err := h.q.Submit("ws01", "ext-codex", "codex", "合成问题")
	if err != nil {
		t.Fatal(err)
	}
	h.id = r.ID
	need := h.run(Frame{Kind: "open"}, "list")
	step := func(want string) {
		t.Helper()
		f, err := c.Call(t.Context(), r, need, "")
		if err != nil {
			t.Fatal(err)
		}
		need = h.run(f, want)
	}
	setCLIFixture(t, c, "workflow")
	step("before")
	step("idle")
	step("send")
	setCLIFixture(t, c, "retry")
	step("open")
	if need.Retry != "new-id" || need.Reason != "unreachable" {
		t.Fatal("lost nonzero-exit retry receipt", need)
	}
	h.now = h.now.Add(time.Duration(need.Delay) * time.Second)
	need = h.run(Frame{Kind: "open", Retry: need.Retry}, "list")
	setCLIFixture(t, c, "workflow")
	step("before")
	step("send")
	if need.Retry != "new-id" {
		t.Fatal("retry not bound to send")
	}
	step("wait")
	setCLIFixture(t, c, "empty")
	step("probe")
}

func checkCLIFailure(t *testing.T, c *CLIProcess, code string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	f, err := c.Call(ctx, cliReceipt(), Transition{Next: "list"}, "")
	want := fmt.Sprintf("{\"ok\":false,\"error\":{\"code\":%q}}", code)
	if err != nil || f.Kind != "list" || string(f.Envelope) != want || DecodeEnvelope("list", f.Envelope).Why != "unreachable" {
		t.Fatalf("expected %s, got %d bytes and error %v", code, len(f.Envelope), err)
	}
}

func TestCLIProcessEnvelopes(t *testing.T) {
	_, c := cliImage(t)
	for _, mode := range []string{"empty", "excess", "not JSON", "null", "[]", "{\"Ok\":true}", "{\"ok\":true}{}"} {
		setCLIFixture(t, c, mode)
		checkCLIFailure(t, c, "bad_output")
	}
	setCLIFixture(t, c, "MISSING")
	checkCLIFailure(t, c, "cli_missing")
	setCLIFixture(t, c, "limit")
	f, e := c.Call(t.Context(), cliReceipt(), Transition{Next: "list"}, "")
	if e != nil || len(f.Envelope) != 2<<20 || DecodeEnvelope("list", f.Envelope).Why != "" {
		t.Fatal("incorrect inclusive output limit", len(f.Envelope), e)
	}
}

func TestCLIProcessCancellation(t *testing.T) {
	_, c := cliImage(t)
	setCLIFixture(t, c, "sleep")
	n := Transition{Next: "list"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if f, err := c.Call(ctx, cliReceipt(), n, ""); err != context.Canceled || f.Envelope != nil {
		t.Fatal("already cancelled call produced an observation")
	}
	start := time.Now()
	deadline, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	if f, err := c.Call(deadline, cliReceipt(), n, ""); err != context.DeadlineExceeded || f.Envelope != nil {
		t.Fatal("caller deadline misclassified", err)
	}
	// Keep the public timeout table intact while exercising a CLI timeout.
	plan, err := CLIPlanFor(cliReceipt(), n, "")
	if err != nil {
		t.Fatal(err)
	}
	plan.TimeoutMS = 250
	raw := c.run(t.Context(), plan)
	if string(raw) != "{\"ok\":false,\"error\":{\"code\":\"cli_timeout\"}}" || time.Since(start) > 8*time.Second {
		t.Fatal("CLI timeout failed to discard partial stdout and reap child")
	}
}

func TestCLIProcessInterrupt(t *testing.T) {
	_, c := cliImage(t)
	setCLIFixture(t, c, "interrupt")
	ok, err := c.Interrupt(t.Context(), cliReceipt(), "term_A")
	if err != nil || !ok {
		t.Fatalf("interrupt was not accepted: %v, %v", ok, err)
	}
	setCLIFixture(t, c, `{"ok":true,"result":{"send":{"accepted":false}}}`)
	if ok, err := c.Interrupt(t.Context(), cliReceipt(), "term_A"); err != nil || ok {
		t.Fatalf("rejected interrupt accepted: %v, %v", ok, err)
	}
	setCLIFixture(t, c, "not-json")
	if ok, err := c.Interrupt(t.Context(), cliReceipt(), "term_A"); err != nil || ok {
		t.Fatalf("malformed interrupt accepted: %v, %v", ok, err)
	}
	setCLIFixture(t, c, "interrupt")
	for _, p := range []Receipt{
		{Workspace: "ws01", Agent: "other", Sender: "ext-other"},
		{Workspace: "ws99", Agent: "codex", Sender: "ext-codex"},
	} {
		if ok, err := c.Interrupt(t.Context(), p, "term_A"); err != ErrInvalid || ok {
			t.Fatalf("invalid interrupt accepted: %+v, %v", p, err)
		}
	}
	if ok, err := c.Interrupt(t.Context(), cliReceipt(), "term_bad/"); err != ErrInvalid || ok {
		t.Fatalf("invalid handle accepted: %v, %v", ok, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if ok, err := c.Interrupt(ctx, cliReceipt(), "term_A"); err != context.Canceled || ok {
		t.Fatalf("cancelled interrupt produced a result: %v, %v", ok, err)
	}
}

func TestCLIProcessRedactsFailure(t *testing.T) {
	_, c := cliImage(t)
	setCLIFixture(t, c, `{"ok":false,"error":{"message":"synthetic-private-text","code":"runtime_timeout","data":{"details":"synthetic-private-text","orchestrationRequestId":"receipt"}},"private":"synthetic-private-text"}`)
	for _, op := range []string{"wait", "send"} {
		f, err := c.Call(t.Context(), cliReceipt(), Transition{Next: op, Handle: "term_A"}, "")
		v := DecodeEnvelope(op, f.Envelope)
		if err != nil || strings.Contains(string(f.Envelope), "synthetic-private-text") ||
			v.Why != "unreachable" || (op == "send") != (v.Retry == "receipt") {
			t.Fatal("invalid filtered failure", op)
		}
	}
	setCLIFixture(t, c, `{"ok":false,"error":{"message":" Timeout ","code":"private/diagnostic"}}`)
	f, err := c.Call(t.Context(), cliReceipt(), Transition{Next: "wait", Handle: "term_A"}, "")
	if err != nil || strings.Contains(string(f.Envelope), "private") || DecodeEnvelope("wait", f.Envelope).Why != "" {
		t.Fatal("timeout indicator lost or diagnostic leaked")
	}
}

func TestCLIProcessBinding(t *testing.T) {
	path, c := cliImage(t)
	root := filepath.Dir(path)
	for _, name := range []string{"", "orca", "./orca.exe", root, filepath.Join(root, "other.exe"), filepath.Join(root, "missing", filepath.Base(path))} {
		if got, err := NewCLIProcess(name); got != nil || err != ErrInvalid {
			t.Fatal("accepted invalid name or returned path-dependent error")
		}
	}
	if runtime.GOOS == "windows" {
		if _, err := NewCLIProcess(filepath.Join(root, "orca")); err != ErrInvalid {
			t.Fatal("implicitly resolved extension")
		}
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stamp := c.info.ModTime()
	write := func(data []byte) {
		t.Helper()
		if e := os.WriteFile(path, data, 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.Chtimes(path, stamp, stamp); e != nil {
			t.Fatal(e)
		}
	}
	// Same inode, size and timestamp, different bytes.
	original[len(original)-1] ^= 1
	write(original)
	checkCLIFailure(t, c, "cli_missing")
	original[len(original)-1] ^= 1
	write(original)
	moved := filepath.Join(root, "moved")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	checkCLIFailure(t, c, "cli_missing")
	// Same binary under a different inode is a replacement too.
	write(original)
	checkCLIFailure(t, c, "cli_missing")
	write([]byte("#!/bin/sh\n"))
	if _, e := NewCLIProcess(path); e != ErrInvalid {
		t.Fatal("script accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, path); err == nil {
		if _, e := NewCLIProcess(path); e != ErrInvalid {
			t.Fatal("symlink accepted")
		}
		checkCLIFailure(t, c, "cli_missing")
	}
}

func TestCLIProcessClose(t *testing.T) {
	_, c := cliImage(t)
	n := Transition{Next: "close", Handle: "term_A"}
	for _, tc := range []struct {
		mode string
		want bool
	}{
		{"echo", true}, // nonzero exit
		{"{\"ok\":true,\"result\":false}", true},
		{"{\"ok\":1}", true},
		{"{\"ok\":false,\"result\":true}", false},
		{"{\"ok\":[]}", false},
		{"{\"OK\":true}", false},
		{"empty", false},
	} {
		setCLIFixture(t, c, tc.mode)
		f, err := c.Call(t.Context(), cliReceipt(), n, "")
		if err != nil || f.Handle != n.Handle || f.CLIClosed() != tc.want {
			t.Fatalf("close acknowledgement %s: error %v", tc.mode, err)
		}
		f.Kind = "wait"
		if f.CLIClosed() {
			t.Fatal("wrong phase accepted as close")
		}
	}
}

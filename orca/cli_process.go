package orca

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"debug/pe"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// CLIProcess binds an operator-supplied local binary. It holds no messages
// or handles. The caller owns authorization, queue ordering and retries.
type CLIProcess struct {
	path     string
	info     os.FileInfo
	digest   [sha256.Size]byte
	worktree string
}

// WithWorktree binds the validated selector to a copy. It retains the
// executable's verified identity and does not reopen or launch anything.
func (c *CLIProcess) WithWorktree(selector string) (*CLIProcess, error) {
	if c == nil || c.info == nil || selector != "" && !ValidWorktree(selector) {
		return nil, ErrInvalid
	}
	bound := *c
	bound.worktree = selector
	return &bound, nil
}

// NewCLIProcess does not search PATH or launch a program. Only native
// executables in an operator-controlled directory are supported.
func NewCLIProcess(executable string) (*CLIProcess, error) {
	path := filepath.FromSlash(executable)
	base := filepath.Base(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || (base != "orca" && base != "orca.exe") {
		return nil, ErrInvalid
	}
	// An extensionless name would let os/exec try other PATHEXT entries.
	if runtime.GOOS == "windows" && (base != "orca.exe" || len(filepath.VolumeName(path)) != 2 || strings.Contains(path[2:], ":")) {
		return nil, ErrInvalid
	}
	c := &CLIProcess{path: path}
	image, err := c.open(context.Background())
	if err != nil {
		return nil, ErrInvalid
	}
	defer image.Close()
	switch runtime.GOOS {
	case "windows":
		header, e := pe.NewFile(image)
		if e != nil || header.OptionalHeader == nil || header.Characteristics&(pe.IMAGE_FILE_EXECUTABLE_IMAGE|pe.IMAGE_FILE_DLL) != pe.IMAGE_FILE_EXECUTABLE_IMAGE {
			return nil, ErrInvalid
		}
	case "linux":
		header, e := elf.NewFile(image)
		if e != nil || header.Entry == 0 || header.Type != elf.ET_EXEC && header.Type != elf.ET_DYN || c.info.Mode()&0111 == 0 {
			return nil, ErrInvalid
		}
	default:
		return nil, ErrInvalid
	}
	return c, nil
}

// open checks the file identity as well as its contents. An in-place edit
// restoring the old length and mtime must not silently change the binding.
func (c *CLIProcess) open(ctx context.Context) (*os.File, error) {
	for dir := filepath.Dir(c.path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		info, e := os.Lstat(dir)
		if e != nil || !info.IsDir() {
			return nil, ErrInvalid
		}
	}
	entry, err := os.Lstat(c.path)
	if err != nil || !entry.Mode().IsRegular() {
		return nil, ErrInvalid
	}
	file, err := os.Open(c.path)
	if err != nil {
		return nil, ErrInvalid
	}
	reject := func() (*os.File, error) {
		file.Close()
		return nil, ErrInvalid
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(entry, info) ||
		c.info != nil && (!os.SameFile(c.info, info) || c.info.Size() != info.Size() || c.info.Mode() != info.Mode() || !c.info.ModTime().Equal(info.ModTime())) {
		return reject()
	}
	hash := sha256.New()
	for left := info.Size(); left > 0; {
		n, e := io.CopyN(hash, file, min(left, 1<<20))
		if e != nil || ctx.Err() != nil {
			return reject()
		}
		left -= n
	}
	var digest [sha256.Size]byte
	hash.Sum(digest[:0])
	current, err := os.Lstat(c.path)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(info, current) ||
		current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return reject()
	}
	if c.info == nil {
		c.info, c.digest = info, digest
	} else if c.digest != digest {
		return reject()
	}
	return file, nil
}

const cliOutputLimit = 2 << 20

type cliOutput struct {
	data     []byte
	cancel   context.CancelFunc
	overflow bool
}

func (w *cliOutput) Write(p []byte) (int, error) {
	if len(p) > cliOutputLimit-len(w.data) {
		w.overflow = true
		w.cancel()
		return 0, io.ErrShortWrite
	}
	w.data = append(w.data, p...)
	return len(p), nil
}

// Call executes a single due transition, except for the caller's local
// "open". Only the validated argument plan reaches the process. A caller
// cancellation yields no observation. An interrupted send may already have
// reached its destination and must not be automatically submitted again.
func (c *CLIProcess) Call(ctx context.Context, p Receipt, need Transition, command string) (Frame, error) {
	if c == nil || c.info == nil || ctx == nil || need.Next == "open" {
		return Frame{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Frame{}, err
	}
	plan, err := CLIPlanForWorktree(p, need, command, c.worktree)
	if err != nil {
		return Frame{}, err
	}
	raw := c.run(ctx, plan)
	if err := ctx.Err(); err != nil {
		return Frame{}, err
	}
	return Frame{Kind: need.Next, Handle: need.Handle, Retry: need.Retry, Envelope: raw}, nil
}

// Interrupt sends the fixed escape key used by the original bridge's
// `/停` path. It deliberately does not accept arbitrary terminal bytes. The
// caller must already have checked that handle belongs to the same live
// session and route. A successful return means the remote CLI accepted the
// key event, not that the assistant has become idle.
func (c *CLIProcess) Interrupt(ctx context.Context, p Receipt, handle string) (bool, error) {
	if c == nil || ctx == nil || !p.route().valid() || !worktreeEnvironment(p.Workspace) ||
		(p.Agent != "claude" && p.Agent != "codex") || !terminalID.MatchString(handle) {
		return false, ErrInvalid
	}
	plan := CLIPlan{Args: []string{
		"orca", "terminal", "send", "--terminal", handle, "--text", "\x1b",
		"--environment", p.Workspace, "--json",
	}, TimeoutMS: 30_000}
	raw := c.run(ctx, plan)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	var env cliFields
	if len(raw) > cliOutputLimit || json.Unmarshal(raw, &env) != nil || !cliTruthy(env["ok"]) {
		return false, nil
	}
	return cliTruthy(env.object("result").object("send")["accepted"]), nil
}

func (c *CLIProcess) run(ctx context.Context, plan CLIPlan) json.RawMessage {
	const (
		missing = "{\"ok\":false,\"error\":{\"code\":\"cli_missing\"}}"
		timeout = "{\"ok\":false,\"error\":{\"code\":\"cli_timeout\"}}"
		bad     = "{\"ok\":false,\"error\":{\"code\":\"bad_output\"}}"
	)
	image, err := c.open(ctx)
	if err != nil {
		return json.RawMessage(missing)
	}
	defer image.Close()
	path := c.path
	if runtime.GOOS == "linux" {
		// Resolve the already checked descriptor at exec, not a path that
		// could be renamed between verification and startup.
		path = "/proc/self/fd/" + strconv.FormatUint(uint64(image.Fd()), 10)
	}
	run, cancel := context.WithTimeout(ctx, time.Duration(plan.TimeoutMS)*time.Millisecond)
	defer cancel()
	output := cliOutput{cancel: cancel}
	cmd := exec.CommandContext(run, path, plan.Args[1:]...)
	configureCLIProcess(cmd)
	cmd.Args[0] = c.path
	cmd.Dir = filepath.Dir(c.path)
	// A nil environment would inherit the bridge's configuration, tokens
	// and loader variables. On Windows Go adds only the required SYSTEMROOT.
	cmd.Env = []string{}
	cmd.Stdout = &output // nil Stdin and Stderr attach the null device.
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	if output.overflow {
		return json.RawMessage(bad)
	}
	if run.Err() != nil {
		return json.RawMessage(timeout)
	}
	// The CLI may exit nonzero while returning a valid failure with a
	// retry ID. Never propagate exec errors, stderr, paths or arguments.
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		if cmd.Process == nil {
			return json.RawMessage(missing)
		}
		return json.RawMessage(bad)
	}
	if bytes.Equal(output.data, []byte("MISSING")) {
		return json.RawMessage(missing)
	}
	data := bytes.ToValidUTF8(output.data, []byte("\ufffd"))
	var env map[string]json.RawMessage
	var ok any
	if len(data) > cliOutputLimit || json.Unmarshal(data, &env) != nil || json.Unmarshal(env["ok"], &ok) != nil {
		return json.RawMessage(bad)
	}
	if !cliTruthy(ok) {
		var detail cliFields
		if raw := env["error"]; len(raw) > 0 && json.Unmarshal(raw, &detail) != nil {
			return json.RawMessage(bad)
		}
		return cliFailure(plan.Args[2], detail)
	}
	return data
}

// CLI diagnostics can echo the full command line. Preserve only the fields
// used by DecodeEnvelope, including opaque send receipts on nonzero exit.
func cliFailure(operation string, detail cliFields) json.RawMessage {
	code := strings.ToLower(detail.text("code"))
	if !blockedWord.MatchString(code) {
		if failureKind(code) == "unreachable" {
			code = "runtime_unavailable"
		} else {
			code = "rejected"
		}
	}
	failure := cliFields{"code": code}
	if operation == "wait" && strings.EqualFold(strings.TrimSpace(detail.text("message")), "timeout") {
		failure["message"] = "timeout"
	}
	if operation == "send" {
		if retry := retryLabel(detail.object("data").text("orchestrationRequestId")); retry != "" {
			failure["data"] = cliFields{"orchestrationRequestId": retry}
		}
	}
	raw, _ := json.Marshal(cliFields{"ok": false, "error": failure})
	return raw
}

// CLIClosed reports the CLI's close acknowledgement. The reference checks
// only the truthiness of "ok"; neither result nor the exit code is a receipt.
// The caller must match the handle to its active terminal before retiring it.
func (f Frame) CLIClosed() bool {
	var env cliFields
	return f.Kind == "close" && terminalID.MatchString(f.Handle) && len(f.Envelope) <= cliOutputLimit &&
		json.Unmarshal(f.Envelope, &env) == nil && cliTruthy(env["ok"])
}

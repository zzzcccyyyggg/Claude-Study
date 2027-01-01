package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net"

	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"wscompute/internal/recoveredstation/fence"
	"wscompute/internal/recoveredstation/mcpauth"
	"wscompute/internal/recoveredstation/proto"
	"wscompute/internal/recoveredstation/spool"
)

const stationVersion = "1.4.1-cedar"
const usage = "usage: compute-station pair|run|pause|resume|stop|mcp-init|mcp-check|--version"

type config struct {
	User        string `json:"user"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	ProxyJump   string `json:"proxyJump"`
	HostKey     string `json:"hostKey"`
	StationName string `json:"stationName"`
	KeyPath     string `json:"keyPath"`
}

type control struct {
	Paused  bool `json:"paused"`
	Stopped bool `json:"stopped"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "compute-station:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "-h" || args[0] == "--help" {
		fmt.Println(usage)
		return nil
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("compute-station " + stationVersion)
		return nil
	}
	dir := os.Getenv("COMPUTE_STATION_STATE_DIR")
	if dir == "" {
		var err error
		dir, err = os.UserCacheDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(dir, "compute-station")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch args[0] {
	case "pair":
		return pair(ctx, dir, args[1:])
	case "run":
		return runStation(ctx, dir, args[1:])
	case "pause", "resume", "stop":
		if len(args) != 1 {
			return errors.New(usage)
		}
		return controlAction(dir, args[0])
	case "mcp-init":
		if len(args) != 1 {
			return errors.New(usage)
		}
		_, err := mcpauth.EnsureDir(dir)
		return err
	case "mcp-check":
		if len(args) != 3 {
			return errors.New("usage: compute-station mcp-check <server> <tool>")
		}
		return mcpauth.Authorize(dir, args[1], args[2])
	default:
		return errors.New(usage)
	}
}

func readJSON(file string, value any) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func saveJSON(file string, value any) error {
	data, err := proto.JSON(value)
	if err != nil {
		return err
	}
	return saveFile(file, append(data, '\n'))
}

func saveFile(file string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(file), ".station-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), file)
}

func audit(dir, stream string, entry any) error {
	data, err := proto.JSON(entry)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "audit-"+stream+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(append(data, '\n'))
	return errors.Join(writeErr, f.Close())
}

func humanAudit(dir, action string) error {
	return audit(dir, "human", map[string]string{"at": time.Now().UTC().Format(time.RFC3339), "action": action})
}

func loadControl(dir string) (control, error) {
	var state control
	err := readJSON(filepath.Join(dir, "control.json"), &state)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return state, err
}

func controlAction(dir, action string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	state, err := loadControl(dir)
	if err != nil {
		return err
	}
	switch action {
	case "pause":
		state.Paused = true
	case "resume":
		state.Paused = false
	case "stop":
		state.Stopped = true
	}
	if err := saveJSON(filepath.Join(dir, "control.json"), state); err != nil {
		return err
	}
	return humanAudit(dir, action)
}

var (
	accountName = regexp.MustCompile(`^ws0[1-8]c$`)
	dnsHost     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)
	jumpHost    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@:,\[\]-]*$`)
)

func (c *config) validate() error {
	if !accountName.MatchString(c.User) || c.Port < 1 || c.Port > 65535 ||
		(net.ParseIP(c.Host) == nil && !dnsHost.MatchString(c.Host)) ||
		(c.ProxyJump != "" && !jumpHost.MatchString(c.ProxyJump)) {
		return errors.New("invalid SSH endpoint configuration")
	}
	parts := strings.Fields(c.HostKey)
	if len(parts) < 2 || parts[0] != "ssh-ed25519" {
		return errors.New("expected a pinned ed25519 host key")
	}
	blob, err := base64.StdEncoding.DecodeString(parts[1])
	prefix := []byte("\x00\x00\x00\x0bssh-ed25519\x00\x00\x00\x20")
	if err != nil || len(blob) != len(prefix)+32 || !bytes.HasPrefix(blob, prefix) {
		return errors.New("invalid ed25519 host key")
	}
	c.HostKey = parts[0] + " " + parts[1]
	return nil
}

func executable(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		return os.Chmod(dir, 0700)
	}
	current, err := user.Current()
	if err != nil {
		return errors.New("cannot identify the owner for SSH key permissions")
	}
	if err := exec.Command("icacls.exe", dir, "/inheritance:r", "/grant:r", "*"+current.Uid+":(OI)(CI)F").Run(); err != nil {
		return errors.New("cannot restrict SSH key directory permissions")
	}
	return nil
}

func writeKnownHosts(file string, c config) error {
	host := c.Host
	if c.Port != 22 {
		host = net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
		if !strings.HasPrefix(host, "[") {
			host = "[" + c.Host + "]:" + strconv.Itoa(c.Port)
		}
	}
	return os.WriteFile(file, []byte(host+" "+c.HostKey+"\n"), 0600)
}

func sshCommand(ctx context.Context, c config, identity, knownHosts string) *exec.Cmd {
	args := []string{
		"-T", "-p", strconv.Itoa(c.Port), "-i", identity,
		"-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
		"-o", `UserKnownHostsFile="` + strings.ReplaceAll(filepath.ToSlash(knownHosts), "%", "%%") + `"`,
		"-o", "GlobalKnownHostsFile=none",
		"-o", "StrictHostKeyChecking=yes", "-o", "UpdateHostKeys=no",
		"-o", "HostKeyAlgorithms=ssh-ed25519", "-o", "ControlPath=none", "-o", "ClearAllForwardings=yes",
		"-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=2",
	}
	if c.ProxyJump != "" {
		args = append(args, "-J", c.ProxyJump)
	} else {
		args = append(args, "-o", "ProxyJump=none", "-o", "ProxyCommand=none")
	}
	args = append(args, "-l", c.User, "--", c.Host, "gate")
	ssh := executable("ssh")
	if runtime.GOOS == "windows" && c.ProxyJump == "" {
		ssh = `C:\Windows\System32\OpenSSH\ssh.exe`
		args = append([]string{"-F", "none", "-o", "IdentityAgent=none"}, args...)
	}
	cmd := childCommand(ctx, ssh, args...)
	cmd.Stderr = os.Stderr
	return cmd
}

func startSSH(cmd *exec.Cmd) (io.WriteCloser, io.ReadCloser, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, nil, err
	}
	return in, out, nil
}

func hello(in io.Writer, out io.Reader, mode string) error {
	bodyJSON := json.RawMessage(`{"role":"station","min":1,"max":1,"agent":"compute-station/` + stationVersion + `"}`)
	if err := proto.WriteFrame(in, proto.Frame{T: "hello", Body: bodyJSON}); err != nil {
		return err
	}
	res, err := proto.ReadFrame(out)
	var body struct {
		Role string `json:"role"`
		V    int    `json:"v"`
		Mode string `json:"mode"`
	}
	if err != nil || res.T != "hello" || json.Unmarshal(res.Body, &body) != nil ||
		body.Role != "gate" || body.V != 1 || body.Mode != mode {
		return errors.New("invalid compute-gate hello")
	}
	return nil
}

func pair(parent context.Context, dir string, args []string) error {
	opts := flag.NewFlagSet("pair", flag.ContinueOnError)
	pairFile := opts.String("pair-file", "", "one-time pair file")
	proxy := opts.String("proxy-jump", "uk-jump", "SSH jump host")
	name := opts.String("station-name", "1号算力站", "station name")
	if err := opts.Parse(args); err != nil {
		return err
	}
	if *pairFile == "" || opts.NArg() != 0 || strings.TrimSpace(*name) == "" {
		return errors.New("usage: compute-station pair --pair-file <file> [--proxy-jump uk-jump] [--station-name 1号算力站]")
	}
	var input struct {
		V int `json:"v"`
		config
		Key    string `json:"key"`
		PairID string `json:"pairId"`
	}
	if readJSON(*pairFile, &input) != nil || input.V != 1 || input.Key == "" || input.PairID == "" {
		return errors.New("invalid or unreadable pair file")
	}
	cfg := input.config
	cfg.ProxyJump, cfg.StationName = *proxy, *name
	cfg.KeyPath = filepath.Join(dir, "station_ed25519")
	if err := cfg.validate(); err != nil {
		return err
	}
	if err := privateDir(dir); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".pair-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	keyPath := filepath.Join(tmp, "station_ed25519")
	keygen := childCommand(ctx, executable("ssh-keygen"), "-q", "-t", "ed25519", "-N", "", "-C", "compute-station", "-f", keyPath)
	if err := keygen.Run(); err != nil {
		return errors.New("station key generation failed")
	}
	pub, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		return errors.New("cannot read generated station public key")
	}
	oneTimeKey, known := filepath.Join(tmp, "one-time"), filepath.Join(tmp, "known_hosts")
	key := strings.ReplaceAll(input.Key, "\r\n", "\n")
	if !strings.HasSuffix(key, "\n") {
		key += "\n"
	}
	if err := os.WriteFile(oneTimeKey, []byte(key), 0600); err != nil {
		return errors.New("cannot store one-time SSH key")
	}
	if err := writeKnownHosts(known, cfg); err != nil {
		return err
	}
	publicFields := strings.Fields(string(pub))
	if len(publicFields) < 2 {
		return errors.New("generated station public key is invalid")
	}
	if err := register(ctx, cfg, oneTimeKey, known, strings.Join(publicFields[:2], " ")); err != nil {
		return err
	}
	if err := os.Remove(oneTimeKey); err != nil {
		return errors.New("cannot remove one-time SSH key")
	}
	if err := os.Rename(keyPath, cfg.KeyPath); err != nil {
		return errors.New("cannot install station SSH key")
	}
	if err := os.Rename(keyPath+".pub", cfg.KeyPath+".pub"); err != nil {
		return errors.New("cannot install station public key")
	}
	if err := saveJSON(filepath.Join(dir, "config.json"), cfg); err != nil {
		return err
	}
	if err := humanAudit(dir, "pair"); err != nil {
		return err
	}
	fmt.Println("Station paired")
	return nil
}

func register(parent context.Context, cfg config, key, known, pub string) error {
	ctx, cancel := context.WithCancel(parent)
	cmd := sshCommand(ctx, cfg, key, known)
	in, out, err := startSSH(cmd)
	if err != nil {
		cancel()
		return err
	}
	defer cmd.Wait()
	defer cancel()
	defer in.Close()
	if err := hello(in, out, "pair"); err != nil {
		return err
	}
	body, _ := proto.JSON(map[string]string{"pub": pub})
	if err := proto.WriteFrame(in, proto.Frame{T: "pair", ID: 1, Body: body}); err != nil {
		return err
	}
	var reply struct {
		OK          bool   `json:"ok"`
		Fingerprint string `json:"fingerprint"`
	}
	res, err := proto.ReadFrame(out)
	if err != nil || res.T != "reply" || res.ID != json.Number("1") ||
		json.Unmarshal(res.Body, &reply) != nil || !reply.OK || reply.Fingerprint == "" {
		return errors.New("pair registration rejected or incomplete")
	}
	return nil
}

type station struct {
	computing       atomic.Bool
	dir, root, name string
	tiers           []string
	limit           int64
	paused          atomic.Bool
	changed         chan struct{}
	nextID          atomic.Uint64
	spool           *spool.Spool
	jobParent       context.Context
	jobMu           sync.Mutex
	running         map[string]context.CancelFunc
	syncExec        map[string]context.CancelFunc
	activeTasks     map[string]context.CancelFunc
	jobWait         sync.WaitGroup
}

func runStation(parent context.Context, dir string, args []string) error {
	opts := flag.NewFlagSet("run", flag.ContinueOnError)
	root := opts.String("root", "", "station working directory")
	limit := opts.Int64("max-disk-mb", 40960, "station size limit in MiB")
	tierList := opts.String("tiers", "task", "allowed operation tiers")
	name := opts.String("station-name", "", "override the paired station name")
	if err := opts.Parse(args); err != nil {
		return err
	}
	if *root == "" || opts.NArg() != 0 || *limit != 40960 {
		return errors.New("usage: compute-station run --root <dir> [--max-disk-mb 40960] [--tiers task] [--station-name <name>]")
	}
	if *tierList != "task" {
		return errors.New("this release permits task only")
	}
	if err := verifyBroker(); err != nil {
		return err
	}
	runtime.GOMAXPROCS(1)
	debug.SetMemoryLimit(96 << 20)
	tiers := []string{"task"}
	var cfg config
	if readJSON(filepath.Join(dir, "config.json"), &cfg) != nil || cfg.KeyPath == "" {
		return errors.New("station is not paired")
	}
	if err := cfg.validate(); err != nil {
		return err
	}
	if *name == "" {
		*name = "Cedar"
	}
	if err := os.MkdirAll(*root, 0700); err != nil {
		return err
	}
	realRoot, err := fence.ResolveDir(*root, "")
	if err != nil {
		return err
	}
	lock, err := lockStation(filepath.Join(dir, "station.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	state, err := loadControl(dir)
	if err != nil {
		return err
	}
	wal, err := spool.Open(dir, spool.DefaultMaxBytes)
	if err != nil {
		return err
	}
	state.Stopped = false
	if err := saveJSON(filepath.Join(dir, "control.json"), state); err != nil {
		return err
	}
	pidPath := filepath.Join(dir, "station.pid")
	if err := saveFile(pidPath, []byte(strconv.Itoa(os.Getpid())+"\n")); err != nil {
		return err
	}
	defer os.Remove(pidPath)
	if err := humanAudit(dir, "start"); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".run-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	known := filepath.Join(tmp, "known_hosts")
	if err := writeKnownHosts(known, cfg); err != nil {
		return err
	}

	ctx, stop := context.WithCancel(parent)
	defer stop()
	s := station{dir: dir, root: realRoot, name: *name, tiers: tiers, limit: *limit, changed: make(chan struct{}, 1),
		spool: wal, jobParent: ctx, running: make(map[string]context.CancelFunc), syncExec: make(map[string]context.CancelFunc)}
	s.paused.Store(state.Paused)
	go s.monitor(ctx, stop)
	for ctx.Err() == nil {
		err := s.connect(ctx, cfg, known)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "compute-station: SSH session ended:", err)
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
		timer.Stop()
	}
	s.jobWait.Wait()
	return nil
}

func (s *station) monitor(ctx context.Context, stop context.CancelFunc) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			state, err := loadControl(s.dir)
			if err != nil {
				stop()
				return
			}
			if state.Stopped {
				stop()
				return
			}
			if state.Paused != s.paused.Swap(state.Paused) {
				if state.Paused {
					s.cancelJobs()
				}
				s.notify()
			}
		}
	}
}

func (s *station) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *station) connect(parent context.Context, cfg config, known string) error {
	ctx, cancel := context.WithCancel(parent)
	cmd := sshCommand(ctx, cfg, cfg.KeyPath, known)
	in, out, err := startSSH(cmd)
	if err != nil {
		cancel()
		return err
	}
	var jobs sync.WaitGroup
	uploads := uploadStore{items: make(map[string]*upload)}
	defer func() {
		cancel()
		in.Close()
		out.Close()
		_ = cmd.Wait()
		jobs.Wait()
		uploads.expire(true)
	}()
	handshakeDeadline := time.AfterFunc(25*time.Second, cancel)
	err = hello(in, out, "station")
	handshakeDeadline.Stop()
	if err != nil {
		return err
	}
	var output sync.Mutex
	send := func(frame proto.Frame) error {
		output.Lock()
		defer output.Unlock()
		err := proto.WriteFrame(in, frame)
		if err != nil {
			cancel()
		}
		return err
	}
	status := func() error {
		size, _, _ := fence.UsageContext(ctx, s.root)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		body, _ := proto.JSON(proto.StationStatus{
			Station: s.name, Version: stationVersion, Paused: s.paused.Load(),
			Tiers: s.tiers, UsedMB: size / fence.MiB, LimitMB: s.limit,
		})
		return send(proto.Frame{T: "station.status", Body: body})
	}
	if err := status(); err != nil {
		return err
	}
	jobs.Add(1)
	go func() {
		defer jobs.Done()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				uploads.expire(false)
			case <-s.changed:
			}
			if status() != nil {
				return
			}
		}
	}()
	slots := make(chan struct{}, 4)
	for ctx.Err() == nil {
		frame, err := proto.ReadFrame(out)
		if err != nil {
			return err
		}
		switch frame.T {
		case "ping":
			if err := send(proto.Frame{T: "pong", ID: frame.ID, Body: frame.Body}); err != nil {
				return err
			}
		case "rpc":
			select {
			case slots <- struct{}{}:
				jobs.Add(1)
				go func(req proto.Frame) {
					defer jobs.Done()
					defer func() { <-slots }()
					reply := s.handle(ctx, req, &uploads)
					if ctx.Err() == nil {
						_ = send(reply)
					}
				}(frame)
			default:
				s.record(strconv.FormatUint(s.nextID.Add(1), 10), "unknown", "", "busy", time.Now(), -1, nil)
				if err := send(proto.ErrorFrame(frame.ID, "busy", "station queue is full")); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

type operation struct {
	Op      string   `json:"op"`
	Path    string   `json:"path"`
	Pattern string   `json:"pattern"`
	Offset  int64    `json:"offset"`
	Limit   int      `json:"limit"`
	Name    string   `json:"name"`
	Args    []string `json:"args"`
	Lang    string   `json:"lang"`
	Script  *string  `json:"script"`
	Timeout *int     `json:"timeout"`
	UKNet   bool     `json:"uk_net"`
	JobID   string   `json:"job_id"`
	After   uint64   `json:"after_seq"`
	Command string   `json:"command"`
	CWD     string   `json:"cwd"`
}

type rpcFailure struct {
	code, detail string
}

func (e rpcFailure) Error() string { return e.detail }

func (s *station) handle(ctx context.Context, req proto.Frame, uploads *uploadStore) (reply proto.Frame) {
	start := time.Now()
	id := strconv.FormatUint(s.nextID.Add(1), 10)
	var op operation
	var tier, status string
	exit := -1
	defer func() { s.record(id, op.Op, tier, status, start, exit, auditDetail(op)) }()
	fail := func(code, message string) proto.Frame {
		status = code
		return proto.ErrorFrame(req.ID, code, message)
	}
	if json.Unmarshal(req.Body, &op) != nil {
		op.Op = "unknown"
		return fail("bad_request", "invalid RPC body")
	}
	tier = proto.Tier(op.Op)
	if tier == "" {
		op.Op = "unknown"
		return fail("unsupported_op", "unsupported op")
	}
	if ctx.Err() != nil {
		return fail("canceled", "station is stopping")
	}
	if s.paused.Load() {
		return fail("paused", "station is paused")
	}
	if op.Op == "cmd" || tier != "task" || !slices.Contains(s.tiers, tier) {
		return fail("tier_denied", "required tier is not enabled")
	}

	if tier == "task" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 110*time.Second)
		s.jobMu.Lock()
		if s.paused.Load() {
			s.jobMu.Unlock()
			cancel()
			return fail("paused", "station is paused")
		}
		if s.activeTasks == nil {
			s.activeTasks = make(map[string]context.CancelFunc)
		}
		s.activeTasks[id] = cancel
		s.jobMu.Unlock()
		defer func() { cancel(); s.jobMu.Lock(); delete(s.activeTasks, id); s.jobMu.Unlock() }()
	}
	var data any
	var err error
	switch op.Op {
	case "ls":
		data, err = s.list(op.Path)
	case "search":
		data, err = s.find(ctx, op.Pattern, op.Path)
	case "read":
		data, err = s.read(ctx, op)
	case "write":
		var chunk proto.WriteChunk
		if json.Unmarshal(req.Body, &chunk) != nil {
			return fail("bad_request", "invalid write chunk")
		}
		data, err = s.write(ctx, uploads, chunk)
		if err == nil {
			s.notify()
		}
	case "task":
		data, err = s.task(ctx, op.Name, op.Args)
	case "job.start":
		data, err = s.startJob(op)
	case "job.logs":
		data, err = s.jobLogs(op)
	case "job.list":
		jobs := s.spool.List()
		data = map[string]any{"jobs": jobs[:min(len(jobs), 100)]}
	case "script":
		result, err := s.script(ctx, op, id)
		if err != nil {
			return failRPC(req.ID, err, &status)
		}
		exit = result.ExitCode
		status = "ok"
		typ := "reply"
		if result.Code != "" {
			status, typ = result.Code, "error"
		}
		return scriptFrame(req.ID, typ, result)

	}
	if err != nil {
		return failRPC(req.ID, err, &status)
	}
	body, err := proto.JSON(data)
	if err != nil || len(body) > proto.MaxFrame-256 {
		return fail("response_too_large", "response exceeds the frame limit")
	}
	exit, status = 0, "ok"
	return proto.Frame{T: "reply", ID: req.ID, Body: body}
}

func failRPC(id any, err error, status *string) proto.Frame {
	var failure rpcFailure
	if !errors.As(err, &failure) {
		failure = rpcFailure{"io_error", "station file operation failed"}
	}
	*status = failure.code
	return proto.ErrorFrame(id, failure.code, failure.detail)
}

func auditDetail(op operation) map[string]any {
	detail := make(map[string]any)
	if slices.Contains([]string{"sysinfo", "hash", "du", "find", "cedar", "summary", "batch", "backtest", "grid"}, op.Name) {
		detail["task"] = op.Name
	}
	if slices.Contains([]string{"python", "node", "powershell"}, op.Lang) {
		detail["lang"] = op.Lang
	}
	if op.Script != nil {
		sum := sha256.Sum256([]byte(*op.Script))
		detail["script_sha256"] = hex.EncodeToString(sum[:])
		detail["script_bytes"] = len(*op.Script)
	}
	if len(detail) == 0 {
		return nil
	}
	return detail
}

func (s *station) record(id, op, tier, status string, start time.Time, exit int, detail map[string]any) {
	entry := map[string]any{
		"at": start.UTC().Format(time.RFC3339), "task_id": id,
		"op": op, "tier": tier, "status": status, "duration_ms": time.Since(start).Milliseconds(), "exit_code": exit,
	}
	if len(detail) > 0 {
		entry["detail"] = detail
	}
	err := audit(s.dir, "ai", entry)
	if err != nil {
		fmt.Fprintln(os.Stderr, "compute-station: cannot write AI audit")
	}
}

func (s *station) list(rel string) (any, error) {
	dir, err := fence.ResolveDir(s.root, rel)
	if err != nil {
		return nil, rpcFailure{"invalid_path", "cannot resolve directory"}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type entry struct {
		Name    string `json:"name"`
		IsDir   bool   `json:"is_dir"`
		Size    int64  `json:"size"`
		ModTime string `json:"mod_time"`
	}
	items := make([]entry, 0, len(entries))
	for _, item := range entries {
		info, err := item.Info()
		if err != nil {
			return nil, err
		}
		items = append(items, entry{info.Name(), info.IsDir(), info.Size(), info.ModTime().UTC().Format(time.RFC3339)})
	}
	return map[string]any{"entries": items}, nil
}

func (s *station) find(ctx context.Context, pattern, rel string) (any, error) {
	dir, err := fence.ResolveDir(s.root, rel)
	if err != nil {
		return nil, rpcFailure{"invalid_path", "cannot resolve directory"}
	}
	if pattern == "" {
		return nil, rpcFailure{"bad_request", "missing search pattern"}
	}
	pattern = strings.ToLower(pattern)
	matches := make([]string, 0)
	err = filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if file == dir {
			return nil
		}
		name := strings.ToLower(entry.Name())
		glob, _ := path.Match(pattern, name)
		if glob || strings.Contains(name, pattern) {
			relative, err := filepath.Rel(s.root, file)
			if err != nil {
				return err
			}
			matches = append(matches, filepath.ToSlash(relative))
			if len(matches) == 200 {
				return fs.SkipAll
			}
		}
		return nil
	})
	return map[string]any{"matches": matches}, err
}

func (s *station) openFile(rel string) (*os.File, fs.FileInfo, error) {
	file, err := fence.Resolve(s.root, rel)
	if err != nil {
		return nil, nil, rpcFailure{"invalid_path", "cannot resolve file"}
	}
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil, rpcFailure{"invalid_path", "file must be a readable regular file"}
	}
	in, err := os.Open(file)
	if err != nil {
		return nil, nil, err
	}
	info, err = in.Stat()
	if err != nil || !info.Mode().IsRegular() {
		in.Close()
		return nil, nil, rpcFailure{"invalid_path", "file must be a readable regular file"}
	}
	if err := checkSingleLink(in); err != nil {
		in.Close()
		return nil, nil, err
	}
	return in, info, nil
}

type contextReader struct {
	context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func digest(ctx context.Context, f *os.File) (string, error) {
	hash := sha256.New()
	if _, err := io.Copy(hash, contextReader{ctx, f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (s *station) read(ctx context.Context, op operation) (proto.Chunk, error) {
	if op.Limit == 0 {
		op.Limit = proto.ChunkSize
	}
	if op.Offset < 0 || op.Limit < 0 || op.Limit > proto.ChunkSize {
		return proto.Chunk{}, rpcFailure{"bad_request", "invalid read offset or limit"}
	}
	file, info, err := s.openFile(op.Path)
	if err != nil {
		return proto.Chunk{}, err
	}
	defer file.Close()
	if op.Offset > info.Size() {
		return proto.Chunk{}, rpcFailure{"bad_offset", "offset is past the end of the file"}
	}
	n := min(info.Size()-op.Offset, int64(op.Limit))
	result := proto.Chunk{Data: make([]byte, n), TotalSize: info.Size(), EOF: op.Offset+n == info.Size()}
	if n > 0 {
		if _, err := file.ReadAt(result.Data, op.Offset); err != nil {
			return proto.Chunk{}, err
		}
	}
	if result.EOF {
		result.SHA256, err = digest(ctx, file)
	}
	return result, err
}

type upload struct {
	file    *os.File
	hash    hash.Hash
	offset  int64
	id      string
	touched time.Time
}

type uploadStore struct {
	mu    sync.Mutex
	items map[string]*upload
}

func (u *uploadStore) remove(target string) {
	item := u.items[target]
	_ = item.file.Close()
	_ = os.Remove(item.file.Name())
	delete(u.items, target)
}

func (u *uploadStore) expire(all bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for target, item := range u.items {
		if all || time.Since(item.touched) > 2*time.Minute {
			u.remove(target)
		}
	}
}

func isGitControlPath(rel string) bool {
	norm := strings.ReplaceAll(rel, `\`, "/")
	for _, part := range strings.Split(norm, "/") {
		lower := strings.ToLower(strings.TrimSpace(part))
		if lower == ".git" || lower == ".gitattributes" || lower == ".gitmodules" {
			return true
		}
	}
	return false
}

func (s *station) write(ctx context.Context, uploads *uploadStore, chunk proto.WriteChunk) (proto.WriteResult, error) {
	var result proto.WriteResult
	if chunk.Offset < 0 || chunk.Data == nil || len(chunk.Data) > proto.ChunkSize ||
		(len(chunk.Data) == 0 && !chunk.EOF) || len(chunk.TransferID) > 128 {
		return result, rpcFailure{"bad_request", "invalid write chunk"}
	}
	if isGitControlPath(chunk.Path) {
		return result, rpcFailure{"invalid_path", "writing git control files is not permitted"}
	}
	target, err := fence.Resolve(s.root, chunk.Path)
	if err != nil {
		return result, rpcFailure{"invalid_path", "cannot resolve destination"}
	}
	if info, err := os.Lstat(target); err == nil && !info.Mode().IsRegular() {
		return result, rpcFailure{"invalid_path", "destination must be a regular file"}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	uploads.mu.Lock()
	defer uploads.mu.Unlock()
	slot := target
	if runtime.GOOS == "windows" {
		slot = strings.ToLower(slot)
	}
	item := uploads.items[slot]
	if item != nil && (chunk.Truncate || item.id != chunk.TransferID) {
		return result, rpcFailure{"busy", "a transfer is already active for this destination"}
	}
	if (item == nil && (!chunk.Truncate || chunk.Offset != 0)) || (item != nil && chunk.Offset != item.offset) {
		return result, rpcFailure{"bad_offset", "write offset must follow the last accepted chunk"}
	}
	size, _, err := fence.UsageContext(ctx, s.root)
	if err != nil {
		return result, err
	}
	if int64(len(chunk.Data)) > s.limit*fence.MiB-size {
		if item != nil {
			uploads.remove(slot)
		}
		return result, rpcFailure{"disk_limit", "write would exceed the disk limit"}
	}
	if item == nil {
		temp, err := os.CreateTemp(filepath.Dir(target), ".station-upload-*")
		if err != nil {
			return result, err
		}
		item = &upload{file: temp, hash: sha256.New(), id: chunk.TransferID}
		uploads.items[slot] = item
	}
	n, err := item.file.Write(chunk.Data)
	if err != nil {
		uploads.remove(slot)
		return result, err
	}
	_, _ = item.hash.Write(chunk.Data)
	item.offset += int64(n)
	item.touched = time.Now()
	result = proto.WriteResult{Written: int64(n), SHA256: hex.EncodeToString(item.hash.Sum(nil))}
	if chunk.EOF {
		defer uploads.remove(slot)
		if targetNow, err := fence.Resolve(s.root, chunk.Path); err != nil || targetNow != target || ctx.Err() != nil {
			return proto.WriteResult{}, rpcFailure{"invalid_path", "destination changed during transfer"}
		}
		if err := item.file.Close(); err != nil {
			return proto.WriteResult{}, err
		}
		if err := os.Rename(item.file.Name(), target); err != nil {
			return proto.WriteResult{}, err
		}
	}
	return result, nil
}

func (s *station) task(ctx context.Context, name string, args []string) (any, error) {
	switch name {
	case "cedar", "summary", "batch", "backtest", "grid":
		return s.cedar(ctx, name, args)
	case "sysinfo":
		if len(args) != 0 {
			break
		}
		size, _, err := fence.UsageContext(ctx, s.root)
		if err != nil {
			return nil, err
		}
		result := map[string]any{
			"cpu_count": runtime.NumCPU(), "os": runtime.GOOS, "arch": runtime.GOARCH,
			"tiers": s.tiers, "used_mb": size / fence.MiB, "limit_mb": s.limit,
		}
		if runtime.GOOS == "windows" {
			total, free, err := windowsMemory(ctx)
			if err != nil {
				return nil, rpcFailure{"sysinfo_failed", "Windows memory statistics unavailable"}
			}
			result["memory_total_bytes"], result["memory_available_bytes"] = total, free
		}
		return result, nil
	case "hash":
		if len(args) != 1 {
			break
		}
		file, _, err := s.openFile(args[0])
		if err != nil {
			return nil, err
		}
		defer file.Close()
		sum, err := digest(ctx, file)
		return map[string]string{"sha256": sum}, err
	case "du":
		if len(args) > 1 {
			break
		}
		rel := ""
		if len(args) == 1 {
			rel = args[0]
		}
		dir, err := fence.ResolveDir(s.root, rel)
		if err != nil {
			return nil, rpcFailure{"invalid_path", "cannot resolve directory"}
		}
		size, files, err := fence.UsageContext(ctx, dir)
		return map[string]int64{"bytes": size, "files": files}, err
	case "find":
		if len(args) == 1 {
			return s.find(ctx, args[0], "")
		}
		if len(args) == 2 {
			return s.find(ctx, args[0], args[1])
		}
	default:
		return nil, rpcFailure{"unsupported_task", "unsupported task"}
	}
	return nil, rpcFailure{"bad_request", "invalid task arguments"}
}

func childCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	if runtime.GOOS == "windows" {
		cmd.Cancel = func() error {
			killCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			taskkill := "taskkill.exe"
			if root := os.Getenv("SYSTEMROOT"); root != "" {
				taskkill = filepath.Join(root, "System32", taskkill)
			}
			pid := strconv.Itoa(cmd.Process.Pid)
			if err := exec.CommandContext(killCtx, taskkill, "/T", "/F", "/PID", pid).Run(); err == nil {
				return nil
			}
			return cmd.Process.Kill()
		}
	}
	return cmd
}

type captured struct {
	data      bytes.Buffer
	truncated bool
}

func (c *captured) Write(p []byte) (int, error) {
	n := min(len(p), proto.ChunkSize-c.data.Len())
	_, _ = c.data.Write(p[:n])
	c.truncated = c.truncated || n < len(p)
	return len(p), nil
}

type scriptResult struct {
	Code            string `json:"code,omitempty"`
	Message         string `json:"message,omitempty"`
	ExitCode        int    `json:"exit_code"`
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	StdoutTruncated bool   `json:"stdout_truncated,omitempty"`
	StderrTruncated bool   `json:"stderr_truncated,omitempty"`
}

type scriptSpec struct {
	ext     string
	timeout time.Duration
}

func scriptSetup(op operation) (scriptSpec, error) {
	var spec scriptSpec
	if op.UKNet {
		return spec, rpcFailure{"network_denied", "network disabled"}
	}
	switch op.Lang {
	case "python":
		spec.ext = ".py"
	case "node":
		spec.ext = ".js"
	case "powershell":
		spec.ext = ".ps1"
	default:
		return spec, rpcFailure{"unsupported_language", "unsupported script interpreter"}
	}
	timeout := 60
	if op.Timeout != nil {
		timeout = *op.Timeout
	}
	if timeout < 1 || timeout > 300 || op.Script == nil {
		return spec, rpcFailure{"bad_request", "script and timeout of 1 to 300 seconds are required"}
	}
	spec.timeout = time.Duration(timeout) * time.Second
	return spec, nil
}

func (s *station) script(parent context.Context, op operation, id string) (scriptResult, error) {
	spec, err := scriptSetup(op)
	if err != nil {
		return scriptResult{ExitCode: -1}, err
	}
	if spec.timeout > 110*time.Second {
		spec.timeout = 110 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, spec.timeout)
	defer cancel()
	if err := s.trackExec("script-"+id, cancel); err != nil {
		return scriptResult{ExitCode: -1}, err
	}
	defer s.untrackExec("script-" + id)
	var stdout, stderr captured
	result, err := s.executeScript(ctx, spec, op, id, &stdout, &stderr)
	result.Stdout, result.Stderr = stdout.data.String(), stderr.data.String()
	result.StdoutTruncated, result.StderrTruncated = stdout.truncated, stderr.truncated
	return result, err
}

func (s *station) executeScript(ctx context.Context, spec scriptSpec, op operation, id string, stdout, stderr io.Writer) (scriptResult, error) {
	result := scriptResult{ExitCode: -1}
	if ctx.Err() != nil || s.paused.Load() || op.UKNet || !slices.Contains(s.tiers, "script") {
		return result, rpcFailure{"tier_denied", "script unavailable"}
	}
	// Never expose live job files through the task file API.
	work := filepath.Join(s.dir, "scratch")
	if err := os.MkdirAll(work, 0700); err != nil {
		return result, err
	}
	dir, err := os.MkdirTemp(work, id+"-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "script"+spec.ext)
	if err := os.WriteFile(file, []byte(*op.Script), 0600); err != nil {
		return result, err
	}
	result.ExitCode, err = sandboxRun(ctx, op.Lang, dir, file, stdout, stderr)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		result.Code, result.Message = "timeout", "script exceeded its timeout"
	case ctx.Err() != nil:
		result.Code, result.Message = "canceled", "station is stopping"
	case err != nil && result.ExitCode < 0:
		result.Code, result.Message = "interpreter_failed", "could not start script interpreter"
	case err != nil:
		result.Code, result.Message = "script_failed", "script exited unsuccessfully"
	}
	return result, nil
}

func scriptFrame(id any, typ string, result scriptResult) proto.Frame {
	for {
		body, _ := proto.JSON(result)
		frame := proto.Frame{T: typ, ID: id, Body: body}
		if len(body) <= proto.MaxFrame-256 {
			return frame
		}
		// Control characters can take more space when escaped as JSON.
		if len(result.Stdout) >= len(result.Stderr) {
			result.Stdout = result.Stdout[:len(result.Stdout)/2]
			result.StdoutTruncated = true
		} else {
			result.Stderr = result.Stderr[:len(result.Stderr)/2]
			result.StderrTruncated = true
		}
	}
}

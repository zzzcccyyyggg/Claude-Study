// Command wxbridge exposes the small, local control surface of the original
// communication-area bridge.  It intentionally remains an offline adapter.
// No command starts WeChat, X11, Orca, or a network connection.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"wscompute/orca"
	"wscompute/wxbridge"
)

const versionText = "wxbridge D5（设计 24、26）"

type cli struct {
	in       io.Reader
	out, err io.Writer
	now      func() time.Time
	sleep    func(time.Duration)
}

func main() {
	os.Exit((&cli{in: os.Stdin, out: os.Stdout, err: os.Stderr, now: time.Now}).run(os.Args[1:]))
}

func (c *cli) run(argv []string) int {
	home, args, explicitHome, code := parseHome(argv, c.err)
	if code != 0 {
		return code
	}
	if len(args) == 0 {
		args = []string{"watch", "--once"}
	}
	// The launcher gates these commands before entering the Python
	// handlers. In particular a disabled calibration must not read input.
	switch args[0] {
	case "pause", "start", "diag", "calibrate":
		if controlOff() {
			fmt.Fprintln(c.err, "微信桥已被管理员关闭（在管理页面的服务状态里可以重新打开）")
			return 3
		}
	}
	switch args[0] {
	case "version":
		if len(args) != 1 {
			return c.usage("version 不接受参数")
		}
		fmt.Fprintln(c.out, versionText)
		return 0
	case "status":
		return c.status(home, args[1:], explicitHome)
	case "pause":
		return c.pause(home, args[1:])
	case "watch", "start":
		if args[0] == "watch" && len(args) > 1 && args[1] == "--ticks" {
			return c.watchTicks(home, args[2:], explicitHome)
		}
		return c.watch(home, args[1:], explicitHome)
	case "diag":
		return c.diag(home, args[1:])
	case "calibrate":
		return c.calibrate(home, args[1:])
	case "worktree":
		return c.worktree(home, args[1:])
	default:
		return c.usage("未知命令：" + args[0])
	}
}

func parseHome(argv []string, errOut io.Writer) (string, []string, bool, int) {
	fs := flag.NewFlagSet("wxbridge", flag.ContinueOnError)
	fs.SetOutput(errOut)
	home := fs.String("home", "", "离线状态目录")
	if err := fs.Parse(argv); err != nil {
		return "", nil, false, 2
	}
	dir := strings.TrimSpace(*home)
	if dir == "" {
		dir = os.Getenv("WXBRIDGE_HOME")
	}
	explicit := dir != ""
	if !explicit && fs.Arg(0) == "watch" && fs.Arg(1) == "--ticks" {
		fmt.Fprintln(errOut, "多轮看守需显式指定 --home 或 WXBRIDGE_HOME")
		return "", nil, false, 2
	}
	if dir == "" {
		if u, err := user.Current(); err == nil && u.HomeDir != "" {
			dir = filepath.Join(u.HomeDir, ".wxbridge")
		} else if h, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(h, ".wxbridge")
		}
	}
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) == filepath.VolumeName(dir)+string(filepath.Separator) {
		fmt.Fprintln(errOut, "状态目录必须是非根绝对路径")
		return "", nil, false, 2
	}
	return filepath.Clean(dir), fs.Args(), explicit, 0
}

func (c *cli) open(dir string) (*wxbridge.Store, int) {
	s, err := wxbridge.OpenStore(dir)
	// A watch observation briefly holds the store's writer lock. Give a
	// concurrent pause or status command time to cross that short write.
	// A busy store alone is not evidence that a watcher owns watch.lock.
	for i := 0; i < 20 && errors.Is(err, wxbridge.ErrStoreBusy); i++ {
		time.Sleep(10 * time.Millisecond)
		s, err = wxbridge.OpenStore(dir)
	}
	if err != nil {
		fmt.Fprintln(c.err, "无法打开离线状态目录：", err)
		return nil, 1
	}
	return s, 0
}

func idleReason() string {
	return "离线名单待更新。" + wxbridge.ConnectionText("no-peers")
}

// The offline watch never publishes a heartbeat. Use its last successful
// idle observation only to suppress an obsolete running /桥 instruction.
func idleAfterRunning(s *wxbridge.Store, status json.RawMessage) bool {
	var fields map[string]json.RawMessage
	var state string
	if json.Unmarshal(status, &fields) != nil || json.Unmarshal(fields["state"], &state) != nil || state != "running" {
		return false
	}
	var last wxbridge.WatchStep
	return s.Load("watch.json", &last) == nil && last.Phase == "no-peers" &&
		last.Run && last.Launch && last.Generation > 0 && !last.Ignored && last.Code == 0
}

func (c *cli) status(dir string, args []string, explicitHome bool) int {
	if len(args) != 0 {
		return c.usage("status 不接受参数")
	}
	if controlOff() {
		result := (wxbridge.StatusSample{Off: true}).Describe(c.now())
		fmt.Fprintln(c.out, result.Text)
		return result.Code
	}
	s, code := c.open(dir)
	if s == nil {
		return code
	}
	defer s.Close()
	var status json.RawMessage
	if err := s.Load("status.json", &status); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(c.err, "状态文件无效：", err)
		return 1
	}
	var roster wxbridge.WatchRoster
	if control := os.Getenv("WXBRIDGE_CONTROL_DIR"); control == "" {
		roster.Local = true
	} else if explicitHome {
		// An unavailable or invalid current roster must never unhide
		// names or a private title from an earlier observation.
		roster, _ = s.StatusRoster(control)
	}
	if roster.Local {
		var contacts json.RawMessage
		_ = s.Load("contacts.json", &contacts)
		roster.Contacts = wxbridge.StatusContacts(contacts)
	}
	var title json.RawMessage
	if roster.Local || len(roster.Contacts) != 0 {
		_ = s.Load("title.json", &title)
	}
	paused, _ := s.Paused()
	result := (wxbridge.StatusSample{Status: status, Title: title, Contacts: roster.Contacts, Off: roster.Off}).Describe(c.now())
	if roster.NoPeers && result.Fresh && idleAfterRunning(s, status) {
		result.Text = idleReason()
	} else if roster.NoPeers && !result.Fresh {
		if len(status) == 0 {
			result.Text = idleReason()
		} else {
			result.Text += "\n" + idleReason()
		}
	}
	if paused && !result.Fresh && !roster.Off {
		result.Text += "\n微信桥当前为人工模式，只看不动。"
	}
	fmt.Fprintln(c.out, result.Text)
	return result.Code
}

func (c *cli) pause(dir string, args []string) int {
	req, err := wxbridge.ParsePause(args)
	if err != nil {
		return c.usage(err.Error())
	}
	s, code := c.open(dir)
	if s == nil {
		return code
	}
	defer s.Close()
	paused, err := s.Paused()
	if err != nil {
		fmt.Fprintln(c.err, "暂停状态无效：", err)
		return 1
	}
	mode := "auto"
	if paused {
		mode = "manual"
	}
	answer := ""
	if prompt := req.Prompt(mode); prompt != "" {
		fmt.Fprint(c.out, prompt)
		if c.in != nil {
			line := bufio.NewScanner(c.in)
			if line.Scan() {
				answer = line.Text()
			}
		}
	}
	result := req.Decide(mode, answer)
	if result.Changed {
		if err := s.SetPaused(result.Mode == "manual"); err != nil {
			fmt.Fprintln(c.err, "保存暂停状态失败：", err)
			return 1
		}
	}
	fmt.Fprintln(c.out, result.Text)
	return result.Code
}

func (c *cli) watch(dir string, args []string, explicitHome bool) int {
	once := false
	for _, arg := range args {
		switch arg {
		case "--once":
			once = true
		default:
			return c.usage("用法：wxbridge watch [--once | --ticks 次数]")
		}
	}
	s, code := c.open(dir)
	if s == nil {
		return code
	}
	defer s.Close()
	guard, code := c.watchLock(s, "")
	if guard == nil {
		return code
	}
	defer guard.Close()
	if controlOff() {
		_ = s.Save("watch.json", wxbridge.WatchStep{Phase: "disabled", Code: 0})
		fmt.Fprintln(c.out, "微信桥已被管理员关闭")
		return 0
	}
	// The command is a single offline observation. The watch lock prevents
	// a second invocation from consuming a running loop's requests. Watch's
	// unexported runtime fields intentionally are not reconstructed from the
	// JSON observation written by a previous invocation.
	var w wxbridge.Watch
	w.Start(once)
	step := w.Poll(c.now(), false, false)
	// Only two explicitly selected offline directories participate. A
	// failed request is retried on the next tick, just as in Bridge.tick.
	if control := os.Getenv("WXBRIDGE_CONTROL_DIR"); step.Run && explicitHome && control != "" {
		roster, _ := s.PollModeRequest(control)
		if roster.Off {
			step = wxbridge.WatchStep{Phase: "disabled"}
		} else if roster.NoPeers {
			step.Phase = "no-peers"
		}
	}
	if err := s.Save("watch.json", step); err != nil {
		fmt.Fprintln(c.err, "保存看守状态失败：", err)
		return 1
	}
	if step.Phase == "disabled" {
		fmt.Fprintln(c.out, "微信桥已被管理员关闭")
	} else if step.Launch {
		fmt.Fprintln(c.out, "离线看守已启动一轮，未连接真实微信")
		if step.Phase == "no-peers" {
			fmt.Fprintln(c.out, idleReason())
		}
	} else {
		fmt.Fprintln(c.out, "离线看守已记录状态")
	}
	return 0
}

func (c *cli) diag(dir string, args []string) int {
	if len(args) != 1 {
		return c.usage("用法：wxbridge diag <步骤编号，例如 1,3,5>")
	}
	steps, err := wxbridge.DiagnosticSteps(args[0])
	if err != nil {
		fmt.Fprintln(c.err, "诊断步骤无效：", err)
		return 2
	}
	s, code := c.open(dir)
	if s == nil {
		return code
	}
	defer s.Close()
	if err := s.Save("diag.json", map[string]any{"steps": steps, "offline": true}); err != nil {
		fmt.Fprintln(c.err, "保存诊断选择失败：", err)
		return 1
	}
	_ = json.NewEncoder(c.out).Encode(map[string]any{"steps": steps, "offline": true})
	return 0
}

type calibrationInput struct {
	Window wxbridge.CalibrationWindow `json:"window"`
	Tracks [][]wxbridge.CursorPoint   `json:"tracks"`
}

func (c *cli) calibrate(dir string, args []string) int {
	if len(args) != 2 || args[0] != "--input" {
		return c.usage("用法：wxbridge calibrate --input <校准 JSON>")
	}
	raw, err := readCalibrationInput(args[1])
	if err != nil {
		fmt.Fprintln(c.err, "无法读取校准输入：", err)
		return 1
	}
	var in calibrationInput
	if json.Unmarshal(raw, &in) != nil {
		fmt.Fprintln(c.err, "校准输入 JSON 无效")
		return 2
	}
	cal, elapsed, err := wxbridge.Calibrate(in.Window, in.Tracks)
	if err != nil {
		fmt.Fprintln(c.err, "校准失败：", err)
		return 2
	}
	s, code := c.open(dir)
	if s == nil {
		return code
	}
	defer s.Close()
	if err := s.Save("layout.json", cal); err != nil {
		fmt.Fprintln(c.err, "保存校准结果失败：", err)
		return 1
	}
	_ = json.NewEncoder(c.out).Encode(map[string]any{"elapsed_ms": elapsed, "layout": cal, "offline": true})
	return 0
}

func readCalibrationInput(path string) ([]byte, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("校准输入路径必须是规范绝对路径")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("校准输入必须是普通文件")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Clean(resolved) != filepath.Clean(path) {
		return nil, errors.New("校准输入不能是符号链接")
	}
	if info.Size() > 1<<20 {
		return nil, errors.New("校准输入过大")
	}
	return os.ReadFile(path)
}

func (c *cli) worktree(dir string, args []string) int {
	if len(args) > 1 {
		return c.usage("用法：wxbridge worktree [path:/家目录|name:名称|branch:名称]")
	}
	s, code := c.open(dir)
	if s == nil {
		return code
	}
	defer s.Close()
	var cfg map[string]json.RawMessage
	if err := s.Load("config.json", &cfg); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(c.err, "配置文件无效：", err)
		return 1
	}
	if cfg == nil {
		cfg = map[string]json.RawMessage{}
	}
	if len(args) == 0 {
		var value string
		if json.Unmarshal(cfg["worktree"], &value) == nil && value != "" {
			fmt.Fprintln(c.out, value)
		} else {
			fmt.Fprintln(c.out, "未指定 worktree")
		}
		return 0
	}
	if !orca.ValidWorktree(args[0]) || strings.Contains(args[0], "..") {
		fmt.Fprintln(c.err, "worktree 选择器无效")
		return 2
	}
	cfg["worktree"], _ = json.Marshal(args[0])
	if err := s.Save("config.json", cfg); err != nil {
		fmt.Fprintln(c.err, "保存 worktree 失败：", err)
		return 1
	}
	fmt.Fprintln(c.out, "已设置 worktree："+args[0])
	return 0
}

func controlOff() bool {
	dir := os.Getenv("WXBRIDGE_CONTROL_DIR")
	if dir == "" {
		if info, err := os.Stat("/tmp/.wxbridge-control"); err == nil && info.IsDir() {
			dir = "/tmp/.wxbridge-control"
		} else {
			dir = "/run/wxbridge-control"
		}
	}
	_, err := os.Lstat(filepath.Join(dir, "off"))
	return err == nil
}

func (c *cli) usage(reason string) int {
	if reason != "" {
		fmt.Fprintln(c.err, reason)
	}
	fmt.Fprintln(c.err, "用法：wxbridge [--home DIR] version|status|pause|start|watch|diag|calibrate|worktree")
	return 2
}

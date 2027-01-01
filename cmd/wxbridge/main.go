// Command wxbridge exposes the small, local control surface of the original
// communication-area bridge.  It intentionally remains an offline adapter.
// No command starts WeChat, X11, Orca, or a network connection.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"wscompute/wxbridge"
)

const versionText = "wxbridge D5（设计 24、26）"

var selectorPattern = regexp.MustCompile(`^(path:/[\p{L}\p{N}_./@+~-]{1,200}|name:[\p{L}\p{N}_ .@+~-]{1,80}|branch:[\p{L}\p{N}_./@+~-]{1,80})$`)

type cli struct {
	out, err io.Writer
	now      func() time.Time
}

func main() { os.Exit((&cli{out: os.Stdout, err: os.Stderr, now: time.Now}).run(os.Args[1:])) }

func (c *cli) run(argv []string) int {
	home, args, code := parseHome(argv, c.err)
	if code != 0 {
		return code
	}
	if len(args) == 0 {
		args = []string{"watch", "--once"}
	}
	switch args[0] {
	case "version":
		if len(args) != 1 {
			return c.usage("version 不接受参数")
		}
		fmt.Fprintln(c.out, versionText)
		return 0
	case "status":
		return c.status(home, args[1:])
	case "pause":
		return c.pause(home, args[1:])
	case "watch", "start":
		return c.watch(home, args[1:])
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

func parseHome(argv []string, errOut io.Writer) (string, []string, int) {
	fs := flag.NewFlagSet("wxbridge", flag.ContinueOnError)
	fs.SetOutput(errOut)
	home := fs.String("home", "", "离线状态目录")
	if err := fs.Parse(argv); err != nil {
		return "", nil, 2
	}
	dir := strings.TrimSpace(*home)
	if dir == "" {
		dir = os.Getenv("WXBRIDGE_HOME")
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
		return "", nil, 2
	}
	return filepath.Clean(dir), fs.Args(), 0
}

func (c *cli) open(dir string) (*wxbridge.Store, int) {
	s, err := wxbridge.OpenStore(dir)
	if err != nil {
		fmt.Fprintln(c.err, "无法打开离线状态目录：", err)
		return nil, 1
	}
	return s, 0
}

func (c *cli) status(dir string, args []string) int {
	if len(args) != 0 {
		return c.usage("status 不接受参数")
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
	var title json.RawMessage
	_ = s.Load("title.json", &title)
	var contacts []string
	_ = s.Load("contacts.json", &contacts)
	paused := false
	var pauseDoc struct {
		Manual bool `json:"manual"`
	}
	if err := s.Load("pause.json", &pauseDoc); err == nil {
		paused = pauseDoc.Manual
	}
	result := (wxbridge.StatusSample{Status: status, Title: title, Contacts: contacts, Off: controlOff()}).Describe(c.now())
	if paused && !result.Fresh {
		result.Text += "\n微信桥当前为人工模式，只看不动。"
	}
	fmt.Fprintln(c.out, result.Text)
	return result.Code
}

func (c *cli) pause(dir string, args []string) int {
	if len(args) > 1 || len(args) == 1 && args[0] != "on" && args[0] != "off" && args[0] != "status" && args[0] != "toggle" {
		return c.usage("用法：wxbridge pause [on|off|status]（不带参数是切换）")
	}
	s, code := c.open(dir)
	if s == nil {
		return code
	}
	defer s.Close()
	var doc struct {
		Manual bool `json:"manual"`
	}
	if err := s.Load("pause.json", &doc); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(c.err, "暂停状态无效：", err)
		return 1
	}
	action := "toggle"
	if len(args) == 1 {
		action = args[0]
	}
	if action == "status" {
		fmt.Fprintln(c.out, pauseText(doc.Manual))
		return 0
	}
	want := doc.Manual
	switch action {
	case "on":
		want = true
	case "off":
		want = false
	case "toggle":
		want = !want
	}
	if want != doc.Manual {
		if err := s.Save("pause.json", struct {
			Manual bool `json:"manual"`
		}{want}); err != nil {
			fmt.Fprintln(c.err, "保存暂停状态失败：", err)
			return 1
		}
	}
	fmt.Fprintln(c.out, pauseText(want))
	return 0
}

func pauseText(manual bool) string {
	if manual {
		return "现在是：已暂停（人工模式）。微信桥只看不动。\n要恢复：wxbridge pause off"
	}
	return "现在是：运行中。微信桥接着工作。\n要暂停：wxbridge pause on"
}

func (c *cli) watch(dir string, args []string) int {
	once := false
	for _, arg := range args {
		switch arg {
		case "--once":
			once = true
		default:
			return c.usage("用法：wxbridge watch [--once]")
		}
	}
	s, code := c.open(dir)
	if s == nil {
		return code
	}
	defer s.Close()
	if controlOff() {
		_ = s.Save("watch.json", wxbridge.WatchStep{Phase: "disabled", Code: 0})
		fmt.Fprintln(c.out, "微信桥已被管理员关闭")
		return 0
	}
	// The command is a single offline observation. The Store lock prevents
	// two live invocations from acting on the same state directory. Watch's
	// unexported runtime fields intentionally are not reconstructed from the
	// JSON observation written by a previous invocation.
	var w wxbridge.Watch
	w.Start(once)
	step := w.Poll(c.now(), false, false)
	if err := s.Save("watch.json", step); err != nil {
		fmt.Fprintln(c.err, "保存看守状态失败：", err)
		return 1
	}
	if step.Launch {
		fmt.Fprintln(c.out, "离线看守已启动一轮，未连接真实微信")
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
	var cfg map[string]any
	if err := s.Load("config.json", &cfg); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(c.err, "配置文件无效：", err)
		return 1
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	if len(args) == 0 {
		if value, ok := cfg["worktree"].(string); ok && value != "" {
			fmt.Fprintln(c.out, value)
		} else {
			fmt.Fprintln(c.out, "未指定 worktree")
		}
		return 0
	}
	if !selectorPattern.MatchString(args[0]) || strings.Contains(args[0], "..") {
		fmt.Fprintln(c.err, "worktree 选择器无效")
		return 2
	}
	cfg["worktree"] = args[0]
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
	info, err := os.Lstat(filepath.Join(dir, "off"))
	return err == nil && info.Mode().IsRegular()
}

func (c *cli) usage(reason string) int {
	if reason != "" {
		fmt.Fprintln(c.err, reason)
	}
	fmt.Fprintln(c.err, "用法：wxbridge [--home DIR] version|status|pause|watch|diag|calibrate|worktree")
	return 2
}

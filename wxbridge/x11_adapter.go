package wxbridge

// This file is a narrow Linux/X11 adapter boundary for the original wxbridge
// desktop helpers. It deliberately contains no automatic startup, login or
// message sending. Callers must explicitly invoke each operation and provide
// a context. Tests can inject a command runner without a desktop session.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

var (
	ErrX11Unsupported = errors.New("X11 desktop adapter requires a Unix desktop")
	ErrX11Input       = errors.New("invalid X11 adapter input")
	ErrX11Command     = errors.New("X11 command failed")
)

// X11Command is passed as an argv array. No shell is involved.
type X11Command struct {
	Name  string
	Args  []string
	Stdin []byte
}

type X11CommandResult struct {
	Code   int
	Stdout []byte
	Stderr []byte
}

// X11CommandRunner is the injectable process boundary. A production caller
// may use OSX11CommandRunner, while tests can return fixed observations.
type X11CommandRunner interface {
	Run(context.Context, X11Command) (X11CommandResult, error)
}

// OSX11CommandRunner executes only the argv supplied by X11Adapter. DISPLAY is
// appended as an environment value and never interpolated into a command.
type OSX11CommandRunner struct {
	Display string
}

func (r OSX11CommandRunner) Run(ctx context.Context, command X11Command) (X11CommandResult, error) {
	if command.Name == "" || !allowedX11Command(command.Name) {
		return X11CommandResult{}, ErrX11Input
	}
	if ctx == nil {
		return X11CommandResult{}, ErrX11Input
	}
	if !x11SupportedOS() {
		return X11CommandResult{}, ErrX11Unsupported
	}
	display := r.Display
	if display == "" {
		display = os.Getenv("DISPLAY")
	}
	if display == "" {
		return X11CommandResult{}, ErrX11Unsupported
	}
	if strings.ContainsAny(display, "\x00\r\n") {
		return X11CommandResult{}, ErrX11Input
	}
	process := exec.CommandContext(ctx, command.Name, command.Args...)
	process.Stdin = bytes.NewReader(command.Stdin)
	var stdout, stderr bytes.Buffer
	process.Stdout = &stdout
	process.Stderr = &stderr
	process.Env = append(os.Environ(), "DISPLAY="+display)
	err := process.Run()
	result := X11CommandResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if err == nil {
		return result, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		result.Code = exit.ExitCode()
		return result, nil
	}
	return result, err
}

func x11SupportedOS() bool {
	switch runtime.GOOS {
	case "linux", "darwin", "freebsd", "netbsd", "openbsd", "dragonfly":
		return true
	default:
		return false
	}
}

func allowedX11Command(name string) bool {
	switch name {
	case "xdotool", "xwininfo", "xclip":
		return true
	default:
		return false
	}
}

type X11Adapter struct {
	Runner       X11CommandRunner
	WindowTitle  string
	ProcessName  string
	TerminalName string
}

func NewX11Adapter(runner X11CommandRunner) *X11Adapter {
	if runner == nil {
		runner = OSX11CommandRunner{}
	}
	return &X11Adapter{Runner: runner, ProcessName: "wechat", TerminalName: "微信桥诊断"}
}

type X11Geometry struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

type X11Window struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	Geometry X11Geometry `json:"geometry"`
}

func validX11ID(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func validPID(value string) bool {
	if value == "" {
		return false
	}
	n, err := strconv.ParseUint(value, 10, 31)
	return err == nil && n > 0
}

func (a *X11Adapter) run(ctx context.Context, name string, args ...string) (X11CommandResult, error) {
	if a == nil || a.Runner == nil || ctx == nil || !allowedX11Command(name) {
		return X11CommandResult{}, ErrX11Input
	}
	return a.Runner.Run(ctx, X11Command{Name: name, Args: append([]string(nil), args...)})
}

func commandText(result X11CommandResult, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if result.Code != 0 {
		return "", fmt.Errorf("%w: exit code %d", ErrX11Command, result.Code)
	}
	return string(result.Stdout), nil
}

func parseWindowIDs(result X11CommandResult, err error) ([]string, error) {
	text, err := commandText(result, err)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, field := range strings.Fields(text) {
		if !validX11ID(field) {
			return nil, ErrX11Input
		}
		ids = append(ids, field)
	}
	return ids, nil
}

func (a *X11Adapter) SearchVisibleByName(ctx context.Context, name string) ([]string, error) {
	if name == "" || strings.ContainsAny(name, "\x00\r\n") {
		return nil, ErrX11Input
	}
	return parseWindowIDs(a.run(ctx, "xdotool", "search", "--onlyvisible", "--name", name))
}

func (a *X11Adapter) SearchVisibleByPID(ctx context.Context, pid string) ([]string, error) {
	if !validPID(pid) {
		return nil, ErrX11Input
	}
	return parseWindowIDs(a.run(ctx, "xdotool", "search", "--onlyvisible", "--pid", pid))
}

func parseXWinInfo(text string) (X11Geometry, bool) {
	patterns := []struct {
		key string
		re  *regexp.Regexp
	}{
		{"x", regexp.MustCompile(`Absolute upper-left X:\s+(-?\d+)`)},
		{"y", regexp.MustCompile(`Absolute upper-left Y:\s+(-?\d+)`)},
		{"w", regexp.MustCompile(`Width:\s+(\d+)`)},
		{"h", regexp.MustCompile(`Height:\s+(\d+)`)},
	}
	values := map[string]int{}
	for _, item := range patterns {
		match := item.re.FindStringSubmatch(text)
		if len(match) != 2 {
			return X11Geometry{}, false
		}
		n, err := strconv.Atoi(match[1])
		if err != nil || (item.key == "w" || item.key == "h") && n <= 0 {
			return X11Geometry{}, false
		}
		values[item.key] = n
	}
	return X11Geometry{X: values["x"], Y: values["y"], W: values["w"], H: values["h"]}, true
}

func parseShellGeometry(text string) (X11Geometry, bool) {
	values := map[string]int{}
	present := map[string]bool{}
	for _, line := range strings.Fields(text) {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(value)
		if err != nil {
			return X11Geometry{}, false
		}
		values[key] = n
		present[key] = true
	}
	if !present["X"] || !present["Y"] || !present["WIDTH"] || !present["HEIGHT"] || values["WIDTH"] <= 0 || values["HEIGHT"] <= 0 {
		return X11Geometry{}, false
	}
	return X11Geometry{X: values["X"], Y: values["Y"], W: values["WIDTH"], H: values["HEIGHT"]}, true
}

func (a *X11Adapter) Geometry(ctx context.Context, id string) (X11Geometry, error) {
	if !validX11ID(id) {
		return X11Geometry{}, ErrX11Input
	}
	result, err := a.run(ctx, "xwininfo", "-id", id)
	if err == nil && result.Code == 0 {
		if geometry, ok := parseXWinInfo(string(result.Stdout)); ok {
			return geometry, nil
		}
	}
	result, err = a.run(ctx, "xdotool", "getwindowgeometry", "--shell", id)
	text, err := commandText(result, err)
	if err != nil {
		return X11Geometry{}, err
	}
	geometry, ok := parseShellGeometry(text)
	if !ok {
		return X11Geometry{}, ErrX11Command
	}
	return geometry, nil
}

func (a *X11Adapter) WindowName(ctx context.Context, id string) (string, error) {
	if !validX11ID(id) {
		return "", ErrX11Input
	}
	result, err := a.run(ctx, "xdotool", "getwindowname", id)
	text, err := commandText(result, err)
	return strings.TrimSpace(text), err
}

func (a *X11Adapter) Activate(ctx context.Context, id string) error {
	if !validX11ID(id) {
		return ErrX11Input
	}
	result, err := a.run(ctx, "xdotool", "windowactivate", "--sync", id)
	if err == nil && result.Code == 0 {
		return nil
	}
	result, err = a.run(ctx, "xdotool", "windowfocus", "--sync", id)
	if err != nil {
		return err
	}
	if result.Code != 0 {
		return fmt.Errorf("%w: exit code %d", ErrX11Command, result.Code)
	}
	return nil
}

func (a *X11Adapter) SetClipboard(ctx context.Context, text string) error {
	if a == nil || a.Runner == nil || ctx == nil || strings.ContainsRune(text, 0) {
		return ErrX11Input
	}
	result, err := a.Runner.Run(ctx, X11Command{Name: "xclip", Args: []string{"-selection", "clipboard", "-i"}, Stdin: []byte(text)})
	if err != nil {
		return err
	}
	if result.Code != 0 {
		return fmt.Errorf("%w: exit code %d", ErrX11Command, result.Code)
	}
	return nil
}

func (a *X11Adapter) Clipboard(ctx context.Context) (string, error) {
	result, err := a.run(ctx, "xclip", "-selection", "clipboard", "-o")
	text, err := commandText(result, err)
	return text, err
}

func (a *X11Adapter) FocusTerminal(ctx context.Context) error {
	if a == nil || a.TerminalName == "" {
		return ErrX11Input
	}
	ids, err := a.SearchVisibleByName(ctx, a.TerminalName)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return ErrX11Command
	}
	return a.Activate(ctx, ids[0])
}

func (a *X11Adapter) MainWindow(ctx context.Context, ids []string) (X11Window, error) {
	if len(ids) == 0 {
		return X11Window{}, ErrX11Input
	}
	windows := make([]X11Window, 0, len(ids))
	for _, id := range ids {
		if !validX11ID(id) {
			return X11Window{}, ErrX11Input
		}
		geometry, err := a.Geometry(ctx, id)
		if err != nil || geometry.W <= 50 || geometry.H <= 50 {
			continue
		}
		name, err := a.WindowName(ctx, id)
		if err != nil {
			continue
		}
		windows = append(windows, X11Window{ID: id, Name: name, Geometry: geometry})
	}
	if len(windows) == 0 {
		return X11Window{}, ErrX11Command
	}
	sort.SliceStable(windows, func(i, j int) bool {
		return windows[i].Geometry.W*windows[i].Geometry.H > windows[j].Geometry.W*windows[j].Geometry.H
	})
	for _, window := range windows {
		name := strings.ToLower(strings.TrimSpace(window.Name))
		if name == "weixin" || name == "微信" || name == "wechat" {
			return window, nil
		}
	}
	return windows[0], nil
}

// FindMainWindow follows the original two-stage search. The caller may pass
// explicit PIDs to avoid an implicit process scan in tests or restricted hosts.
func (a *X11Adapter) FindMainWindow(ctx context.Context, pids []string) (X11Window, error) {
	var ids []string
	if a == nil {
		return X11Window{}, ErrX11Input
	}
	if a.WindowTitle != "" {
		var err error
		ids, err = a.SearchVisibleByName(ctx, a.WindowTitle)
		if err != nil {
			return X11Window{}, err
		}
	} else {
		seen := map[string]bool{}
		for _, pid := range pids {
			found, err := a.SearchVisibleByPID(ctx, pid)
			if err != nil {
				return X11Window{}, err
			}
			for _, id := range found {
				if !seen[id] {
					seen[id] = true
					ids = append(ids, id)
				}
			}
		}
	}
	return a.MainWindow(ctx, ids)
}

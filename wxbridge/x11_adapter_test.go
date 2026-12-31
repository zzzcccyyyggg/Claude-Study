package wxbridge

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
)

type x11FakeRunner struct {
	calls   []X11Command
	outputs map[string][]X11CommandResult
}

func (f *x11FakeRunner) Run(_ context.Context, command X11Command) (X11CommandResult, error) {
	f.calls = append(f.calls, X11Command{Name: command.Name, Args: append([]string(nil), command.Args...), Stdin: append([]byte(nil), command.Stdin...)})
	key := command.Name + " " + strings.Join(command.Args, " ")
	items := f.outputs[key]
	if len(items) == 0 {
		return X11CommandResult{Code: 1}, nil
	}
	result := items[0]
	f.outputs[key] = items[1:]
	return result, nil
}

func fakeResult(text string) X11CommandResult { return X11CommandResult{Stdout: []byte(text)} }

func TestParseX11Geometry(t *testing.T) {
	got, ok := parseXWinInfo("Absolute upper-left X:  -12\nAbsolute upper-left Y: 34\nWidth: 1200\nHeight: 800\n")
	if !ok || got != (X11Geometry{X: -12, Y: 34, W: 1200, H: 800}) {
		t.Fatalf("geometry=%+v ok=%v", got, ok)
	}
	got, ok = parseShellGeometry("X=10 Y=20 WIDTH=600 HEIGHT=400 SCREEN=0")
	if !ok || got != (X11Geometry{X: 10, Y: 20, W: 600, H: 400}) {
		t.Fatalf("shell geometry=%+v ok=%v", got, ok)
	}
	if _, ok = parseXWinInfo("Width: 1\n"); ok {
		t.Fatal("partial xwininfo accepted")
	}
}

func TestX11AdapterFindMainPrefersNamedWindow(t *testing.T) {
	f := &x11FakeRunner{outputs: map[string][]X11CommandResult{
		"xdotool search --onlyvisible --pid 10": {fakeResult("a1 b2\n")},
		"xwininfo -id a1":                       {fakeResult("Absolute upper-left X: 0\nAbsolute upper-left Y: 0\nWidth: 1600\nHeight: 900\n")},
		"xwininfo -id b2":                       {fakeResult("Absolute upper-left X: 5\nAbsolute upper-left Y: 5\nWidth: 500\nHeight: 400\n")},
		"xdotool getwindowname a1":              {fakeResult("搜索\n")},
		"xdotool getwindowname b2":              {fakeResult("Weixin\n")},
	}}
	a := NewX11Adapter(f)
	window, err := a.FindMainWindow(context.Background(), []string{"10"})
	if err != nil {
		t.Fatal(err)
	}
	if window.ID != "b2" || window.Geometry.W != 500 || window.Name != "Weixin" {
		t.Fatalf("window=%+v", window)
	}
}

func TestX11AdapterGeometryFallsBackToXdotool(t *testing.T) {
	f := &x11FakeRunner{outputs: map[string][]X11CommandResult{
		"xwininfo -id 10":                      {{Code: 1}},
		"xdotool getwindowgeometry --shell 10": {fakeResult("X=15 Y=58 WIDTH=1000 HEIGHT=800\n")},
	}}
	a := NewX11Adapter(f)
	got, err := a.Geometry(context.Background(), "10")
	if err != nil || got != (X11Geometry{X: 15, Y: 58, W: 1000, H: 800}) {
		t.Fatalf("geometry=%+v err=%v", got, err)
	}
}

func TestX11AdapterClipboardAndFocus(t *testing.T) {
	f := &x11FakeRunner{outputs: map[string][]X11CommandResult{
		"xclip -selection clipboard -i":             {{}},
		"xclip -selection clipboard -o":             {fakeResult("复制内容")},
		"xdotool search --onlyvisible --name 微信桥诊断": {fakeResult("44\n")},
		"xdotool windowactivate --sync 44":          {{Code: 1}},
		"xdotool windowfocus --sync 44":             {{}},
	}}
	a := NewX11Adapter(f)
	if err := a.SetClipboard(context.Background(), "复制内容"); err != nil {
		t.Fatal(err)
	}
	if got, err := a.Clipboard(context.Background()); err != nil || got != "复制内容" {
		t.Fatalf("clipboard=%q err=%v", got, err)
	}
	if err := a.FocusTerminal(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 5 || string(f.calls[0].Stdin) != "复制内容" {
		t.Fatalf("calls=%+v", f.calls)
	}
}

func TestX11AdapterInputBoundary(t *testing.T) {
	f := &x11FakeRunner{outputs: map[string][]X11CommandResult{
		"xdotool mousemove 10 -20":                   {{}},
		"xdotool mousemove 100 200":                  {{}},
		"xdotool click 3":                            {{}},
		"xdotool key --clearmodifiers ctrl+a Return": {{}},
		"xdotool getmouselocation --shell":           {fakeResult("X=-30\nY=40\nSCREEN=0\nWINDOW=44\n")},
	}}
	a := NewX11Adapter(f)
	ctx := context.Background()
	if err := a.Move(ctx, 10, -20); err != nil {
		t.Fatal(err)
	}
	if err := a.Click(ctx, 100, 200, 3); err != nil {
		t.Fatal(err)
	}
	if err := a.Key(ctx, "ctrl+a", "Return"); err != nil {
		t.Fatal(err)
	}
	if got, err := a.MousePosition(ctx); err != nil || got != (X11Point{X: -30, Y: 40}) {
		t.Fatalf("mouse=%+v err=%v", got, err)
	}
	want := []X11Command{
		{Name: "xdotool", Args: []string{"mousemove", "10", "-20"}},
		{Name: "xdotool", Args: []string{"mousemove", "100", "200"}},
		{Name: "xdotool", Args: []string{"click", "3"}},
		{Name: "xdotool", Args: []string{"key", "--clearmodifiers", "ctrl+a", "Return"}},
		{Name: "xdotool", Args: []string{"getmouselocation", "--shell"}},
	}
	if len(f.calls) != len(want) {
		t.Fatalf("calls=%+v", f.calls)
	}
	for i := range want {
		if f.calls[i].Name != want[i].Name || strings.Join(f.calls[i].Args, "\x00") != strings.Join(want[i].Args, "\x00") {
			t.Fatalf("call[%d]=%+v want=%+v", i, f.calls[i], want[i])
		}
	}
}

func TestX11AdapterInputBoundaryRejectsUnsafeValues(t *testing.T) {
	a := NewX11Adapter(&x11FakeRunner{outputs: map[string][]X11CommandResult{}})
	ctx := context.Background()
	for _, test := range []struct {
		name string
		call func() error
	}{
		{"coordinate too large", func() error { return a.Move(ctx, x11CoordinateLimit+1, 0) }},
		{"button zero", func() error { return a.Click(ctx, 0, 0, 0) }},
		{"button six", func() error { return a.Click(ctx, 0, 0, 6) }},
		{"key empty", func() error { return a.Key(ctx, "") }},
		{"key option", func() error { return a.Key(ctx, "--help") }},
		{"key shell punctuation", func() error { return a.Key(ctx, "ctrl+a;xdotool") }},
		{"key whitespace", func() error { return a.Key(ctx, "ctrl a") }},
		{"key nul", func() error { return a.Key(ctx, "Return\x00") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.call(); !errors.Is(err, ErrX11Input) {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestParseMouseLocationRejectsMalformedOutput(t *testing.T) {
	if got, ok := parseMouseLocation("X=10 Y=20 SCREEN=0"); !ok || got != (X11Point{X: 10, Y: 20}) {
		t.Fatalf("point=%+v ok=%v", got, ok)
	}
	for _, text := range []string{"X=10", "X=1 Y=2 X=3", "X=1000001 Y=2", "X=nope Y=2"} {
		if _, ok := parseMouseLocation(text); ok {
			t.Fatalf("malformed mouse output accepted: %q", text)
		}
	}
}

func TestX11AdapterRejectsUnsafeInputs(t *testing.T) {
	a := NewX11Adapter(&x11FakeRunner{outputs: map[string][]X11CommandResult{}})
	for _, test := range []struct {
		name string
		call func() error
	}{
		{"window id", func() error { _, err := a.Geometry(context.Background(), "10;id"); return err }},
		{"pid", func() error { _, err := a.SearchVisibleByPID(context.Background(), "1 2"); return err }},
		{"name", func() error { _, err := a.SearchVisibleByName(context.Background(), "微信\nxdotool"); return err }},
		{"clipboard nul", func() error { return a.SetClipboard(context.Background(), "bad\x00text") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.call()
			if !errors.Is(err, ErrX11Input) {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestX11CommandRunnerAllowlistAndDisplay(t *testing.T) {
	r := OSX11CommandRunner{Display: ":99"}
	if _, err := r.Run(context.Background(), X11Command{Name: "sh", Args: []string{"-c", "true"}}); !errors.Is(err, ErrX11Input) {
		t.Fatalf("unexpected error=%v", err)
	}
	if r.Display != ":99" {
		t.Fatal("runner display was lost")
	}
	if _, err := (OSX11CommandRunner{Display: ":99\nX=bad"}).Run(context.Background(), X11Command{Name: "xclip"}); !errors.Is(err, ErrX11Input) {
		t.Fatalf("display injection error=%v", err)
	}
}

func TestX11AdapterRejectsNilClipboardInputs(t *testing.T) {
	ctx := context.Background()
	if err := (*X11Adapter)(nil).SetClipboard(ctx, "text"); !errors.Is(err, ErrX11Input) {
		t.Fatalf("nil adapter error=%v", err)
	}
	if err := (&X11Adapter{}).SetClipboard(ctx, "text"); !errors.Is(err, ErrX11Input) {
		t.Fatalf("nil runner error=%v", err)
	}
	if err := NewX11Adapter(&x11FakeRunner{outputs: map[string][]X11CommandResult{}}).SetClipboard(nil, "text"); !errors.Is(err, ErrX11Input) {
		t.Fatalf("nil context error=%v", err)
	}
}

func TestX11CommandRunnerRejectsUnsupportedHost(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows guard is platform-specific")
	}
	_, err := (OSX11CommandRunner{Display: ":99"}).Run(context.Background(), X11Command{Name: "xclip"})
	if !errors.Is(err, ErrX11Unsupported) {
		t.Fatalf("error=%v", err)
	}
}

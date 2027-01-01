// This file is included only by scripts/pc_source_compare.py via go test
// -overlay. Neither the production command nor normal tests read fixtures.
package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
)

type sourceCase struct {
	Kind          string
	Args          []string
	Station       string
	Reply         proto.Msg
	Replies       []proto.Msg
	Catalog       json.RawMessage
	Choice        int
	Unavailable   bool
	MissingDir    bool
	Folder        bool
	VM            bool
	Tool          bool
	Resume        string
	InitialOffset *int64
	Route         bool
	AgentExit     *int
	LaunchError   bool
}

func TestPCSourceCompare(t *testing.T) {
	data, err := os.ReadFile(os.Getenv("PC_COMPARE_CASES"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []sourceCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PC_SOCKET", "")
	t.Setenv("COMPUTE_GATE_SOCKET", "")
	for _, tc := range cases {
		t.Setenv("PC_STATION", tc.Station)
		var result any
		switch tc.Kind {
		case "entry", "scenario":
			result = comparePCEntry(t, tc)
		case "fixed":
			// Only parse. Never submit a task, wait for it or request tools.
			q, bg, err := parseFixedRunArgs(tc.Args)
			if err == nil {
				result = map[string]any{"task": q.Task, "args": q.Args, "background": bg}
			}
		default:
			t.Fatal("unexpected fixture operation")
		}
		b, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		t.Log("PC_COMPARE", string(b))
	}
}

func comparePCEntry(t *testing.T, tc sourceCase) map[string]any {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if tc.Folder {
		old := time.Local
		time.Local = time.FixedZone("fixture", 8*3600)
		defer func() { time.Local = old }()
	}
	if tc.Choice != 0 {
		if err := selectStation(tc.Choice); err != nil {
			t.Fatal(err)
		}
	}
	args, _ := parseGlobalJSON(tc.Args)
	args, _, err := parseStationSelector(args)
	if err == nil && len(args) > 0 {
		switch args[0] {
		case "status", "jobs", "-h", "--help", "help":
		case "toolchain":
			if !tc.Route || !tc.Tool || tc.Kind != "scenario" {
				t.Fatal("toolchain requires a synthetic gate")
			}
		case "port":
			if !tc.Route || tc.Kind != "scenario" {
				t.Fatal("port is restricted to the synthetic route recorder")
			}
		case "vm":
			if tc.Route && tc.Kind == "scenario" && len(args) == 2 && args[1] == "connect" {
				break
			}
			if !tc.VM || tc.Kind != "scenario" || len(args) > 1 && args[1] == "connect" {
				t.Fatal("VM operation outside synthetic request fixture")
			}
		case "站", "用", "run", "wait", "cancel", "ls", "du", "mv", "rm":
			if tc.Kind != "scenario" {
				t.Fatal("requires the synthetic station fixture")
			}
			if args[0] == "run" {
				plan, e := parseFixedPlan(args[1:])
				if e == nil {
					for _, q := range plan.requests {
						if q.Task != "自检" && !isImageTask(q.Task) {
							t.Fatal("fixture only allows images and self-check")
						}
					}
				}
			}
			if (args[0] == "wait" || args[0] == "cancel") && len(args) > 1 && strings.HasPrefix(args[1], "vm-") && !(args[0] == "wait" && len(args) == 2 && tc.Tool && tc.Route && tc.Resume == args[1] && validSafeVMJobID(tc.Resume)) {
				t.Fatal("VM operation outside the fixture")
			}
		default:
			if !strings.HasPrefix(args[0], "未知") {
				t.Fatal("operation outside the fixture")
			}
		}
	}
	path := ""
	request := make(chan proto.Msg, 1)
	dial := func(name string) (*client, error) {
		path = name
		if tc.Unavailable {
			return nil, &net.OpError{Op: "dial", Net: "unix", Err: os.ErrNotExist}
		}
		return serveOne(t, func(msg proto.Msg) proto.Msg {
			request <- msg
			reply := tc.Reply
			reply.ID = msg.ID
			return reply
		}), nil
	}
	// Save both streams because usage errors and status reports have different
	// destinations. This test is deliberately serial.
	stdout, stderr := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = stdout, stderr }()
	temp := t.TempDir()
	capture := func(name string) *os.File {
		f, err := os.CreateTemp(temp, name)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	read := func(f *os.File) string {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	os.Stdout = capture("stdout")
	defer os.Stdout.Close()
	os.Stderr = capture("stderr")
	defer os.Stderr.Close()
	fixture := pcFixture{t: t, replies: tc.Replies}
	if tc.Kind == "scenario" {
		dial = fixture.dial
	}
	cursorFile := ""
	if tc.Resume != "" {
		if !tc.Tool || !tc.Route || !validSafeVMJobID(tc.Resume) || tc.Kind != "scenario" {
			t.Fatal("invalid cursor fixture")
		}
		cache := t.TempDir()
		cursorFile = filepath.Join(cache, "pc", "exec", tc.Resume+".json")
		if tc.InitialOffset != nil {
			if err := os.MkdirAll(filepath.Dir(cursorFile), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cursorFile, []byte(`{"offset":`+strconv.FormatInt(*tc.InitialOffset, 10)+"}"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		dial = func(target string) (*client, error) {
			if target != defaultGate {
				t.Fatal("cross-station cursor")
			}
			c, err := fixture.dial(target)
			c.outputRoot = cache
			return c, err
		}
	}
	loader := func(string) *stationCatalog { return parseStationCatalog(tc.Catalog) }
	links := vmConnectDeps{}
	launches := []string{}
	_, now, sleep := fakeVMClock()
	start := now()
	if tc.Route {
		// Always use the injected fixture. No OS socket, agent process
		// or actual port exists during either half of this comparison.
		if tc.Kind != "scenario" || len(args) == 0 || (args[0] != "vm" && args[0] != "port" && (!tc.Tool || args[0] != "toolchain" && (args[0] != "wait" || tc.Resume == ""))) {
			t.Fatal("route fixture required")
		}
		links = vmConnectDeps{now: now, sleep: sleep,
			status: func(target string) (bool, error) { return vmStatusFor(fixture.dial, target) },
			launch: func(target string) (vmAgentProcess, error) {
				if tc.Tool {
					t.Fatal("toolchain launched an agent")
				}
				launches = append(launches, target)
				if tc.LaunchError {
					return nil, errors.New("fixture: not installed")
				}
				return fakeVMProcess{code: tc.AgentExit}, nil
			},
		}
		old := currentPortClock
		currentPortClock = portClock{now: now, sleep: sleep}
		defer func() { currentPortClock = old }()
	}
	code := reportPCResult(runWithServices(tc.Args, dial, dial, loader, links, func(string) bool { return !tc.MissingDir }))
	if oneShotStation.Load() != 0 {
		t.Fatal("one-shot selector leaked into the next command")
	}
	if tc.Kind == "scenario" {
		calls := fixture.verify()
		if tc.VM {
			var original string
			for _, call := range calls {
				if call["t"] != "vm.files.get" && call["t"] != "vm.files.put" {
					continue
				}
				var body map[string]any
				if json.Unmarshal(call["body"].(json.RawMessage), &body) != nil {
					t.Fatal("VM file request")
				}
				id, _ := body["id"].(string)
				if ok, _ := regexp.MatchString("^[0-9a-f]{32}$", id); !ok || original != "" && original != id {
					t.Fatal("copy ID changed or invalid")
				}
				original = id
				body["id"] = strings.Repeat("0", 32)
				call["body"] = body
			}
		}
		result := map[string]any{"exit": code, "out": read(os.Stdout), "err": read(os.Stderr),
			"calls": calls, "choice": selectedStation()}
		if tc.Route {
			result["launches"] = launches
			result["elapsed_ms"] = now().Sub(start).Milliseconds()
		}
		if cursorFile != "" {
			result["cursor"] = nil
			data, err := os.ReadFile(cursorFile)
			if err == nil {
				var progress map[string]int64
				if json.Unmarshal(data, &progress) != nil || len(progress) != 1 {
					t.Fatal("malformed cursor")
				}
				n, exists := progress["offset"]
				if !exists || n < 0 {
					t.Fatal("invalid cursor")
				}
				result["cursor"] = n
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		return result
	}
	result := map[string]any{"exit": code, "path": path, "out": read(os.Stdout), "err": read(os.Stderr)}
	select {
	case msg := <-request:
		result["request"] = msg
	default:
	}
	if selectedStation() != 1 {
		t.Fatal("one-shot selector changed the persistent or next command's station")
	}
	return result
}

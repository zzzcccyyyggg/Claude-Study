// This file is included only by scripts/pc_source_compare.py via go test
// -overlay. Neither the production command nor normal tests read fixtures.
package main

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"testing"

	"wscompute/proto"
)

type sourceCase struct {
	Kind        string
	Args        []string
	Station     string
	Reply       proto.Msg
	Unavailable bool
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
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PC_SOCKET", "")
	t.Setenv("COMPUTE_GATE_SOCKET", "")
	for _, tc := range cases {
		t.Setenv("PC_STATION", tc.Station)
		var result any
		switch tc.Kind {
		case "entry":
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
	args, _ := parseGlobalJSON(tc.Args)
	args, _, err := parseStationSelector(args)
	if err == nil && len(args) > 0 {
		switch args[0] {
		case "status", "jobs", "-h", "--help", "help":
		default:
			if !strings.HasPrefix(args[0], "未知") {
				t.Fatal("fixture may only request status, jobs, help or an unknown command")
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
	code := reportPCResult(runWithDial(tc.Args, dial))
	result := map[string]any{"exit": code, "path": path, "out": read(os.Stdout), "err": read(os.Stderr)}
	select {
	case msg := <-request:
		result["request"] = msg
	default:
	}
	if oneShotStation.Load() != 0 || selectedStation() != 1 {
		t.Fatal("one-shot selector changed the persistent or next command's station")
	}
	return result
}

// Only used by scripts/pc_fixed_receipt_compare.py via go test -overlay.
package main

import (
	"encoding/json"
	"io"
	"os"
	"strconv"
	"testing"
)

type fixedReceiptCase struct {
	Args   []string
	Frames []string
}

func (c fixedReceiptCase) check(t *testing.T) {
	t.Helper()
	allowed := func(task string) bool {
		return task == "文件校验" || task == "ZIP打包" || task == "ZIP解包"
	}
	args := c.Args
	if len(args) > 0 && args[0] == "--json" {
		args = args[1:]
	}
	if len(args) < 2 || len(c.Frames) < 1 || len(c.Frames) > 5 {
		t.Fatal("invalid fixture length")
	}
	switch args[0] {
	case "run":
		task, _, err := parseFixedRunArgs(args[1:])
		if err != nil || !allowed(task.Task) {
			t.Fatal("only checksum and ZIP receipts are permitted")
		}
	case "wait", "cancel":
		if len(args) != 2 || args[1] != "job-1" {
			t.Fatal("expected the fixture job")
		}
	default:
		t.Fatal("unexpected fixture operation")
	}
	for _, frame := range c.Frames {
		var header struct{ Task string }
		if len(frame) > 2048 || json.Unmarshal([]byte(frame), &header) != nil || !allowed(header.Task) {
			t.Fatal("unexpected receipt")
		}
	}
}

func TestPCFixedReceiptCompare(t *testing.T) {
	b, err := os.ReadFile(os.Getenv("PC_FIXED_RECEIPTS"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []fixedReceiptCase
	if err := json.Unmarshal(b, &cases); err != nil || len(cases) == 0 {
		t.Fatal("invalid synthetic cases", err)
	}
	for i, c := range cases {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			c.check(t)
			// runArchiveReplies checks each outbound request, argument list,
			// connection and sequence number using only net.Pipe.
			old := os.Stderr
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			defer func() { os.Stderr = old; w.Close() }()
			os.Stderr = w
			out, callErr := runArchiveReplies(t, c.Args, c.Frames...)
			code := reportPCResult(callErr)
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			os.Stderr = old
			diagnostics, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			line, err := json.Marshal(map[string]any{"index": i, "exit": code, "out": out, "err": string(diagnostics)})
			if err != nil {
				t.Fatal(err)
			}
			t.Log("PC_FIXED_RECEIPT", string(line))
		})
	}
}

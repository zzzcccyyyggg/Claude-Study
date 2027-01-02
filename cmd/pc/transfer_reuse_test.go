package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/station"
	"wscompute/vmagent"
)

// Each phase joins all data lanes and shuts down the gate and disk before
// the next one opens them. Only the isolated desktop survives between phases.
func TestTransferPipeReuseAcrossRestart(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(t.TempDir(), "input.bin")
	data := bytes.Repeat([]byte("B"), station.InlineBytes+17)
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	const original = "素材/初稿/一.bin"
	const second = "素材/二.bin"
	const moved = "素材/归档/一.bin"
	const third = "成果/三.bin"
	for _, step := range []struct {
		name, path, from string
		same, text       bool
	}{
		{"upload", original, "", false, false},
		{"reopen", second, original, true, false},
		{"identical", second, "", true, false},
		{"move_and_remove", "", "", false, false},
		{"reopen_after_move", third, moved, true, true},
	} {
		t.Run(step.name, func(t *testing.T) {
			var writes, commits, puts, lanes atomic.Int64
			c := newTransferPipe(t, base, 32<<20, func(req, reply proto.Msg) {
				if req.T == "put" {
					puts.Add(1)
				}
				if req.T != "fixture.folder" {
					return
				}
				var part station.FileSlice
				if err := req.Decode(&part); err != nil {
					t.Error(err)
					return
				}
				switch part.Op {
				case "write":
					writes.Add(int64(len(part.Data)))
				case "commit":
					commits.Add(1)
				}
			})
			open := c.openLane
			c.openLane = func(token string, n int) (net.Conn, error) {
				lanes.Add(1)
				return open(token, n)
			}
			if step.name == "move_and_remove" {
				var mv struct{ Moved bool }
				if err := syncRequest(c, "mv", station.MoveReq{From: "素材/初稿", To: "素材/归档"}, &mv, 5*time.Second, nil); err != nil || !mv.Moved {
					t.Fatal(mv, err)
				}
				var rm station.RmReply
				if err := syncRequest(c, "rm", station.PathReq{Path: second}, &rm, 5*time.Second, nil); err != nil || rm.Removed != 1 {
					t.Fatal(rm, err)
				}
				return
			}
			out, err := capturePCStdout(t, func() error {
				return runPut(c, []string{source, step.path}, !step.text)
			})
			if err != nil {
				t.Fatal(out, err)
			}
			t.Logf("put=%d lanes=%d write_bytes=%d commit=%d %s", puts.Load(), lanes.Load(), writes.Load(), commits.Load(), strings.TrimSpace(out))
			if step.text {
				if !strings.Contains(out, step.from) || !strings.Contains(out, step.path) || !strings.Contains(out, "没有再传") {
					t.Error(out)
				}
			} else {
				var got fileReceipt
				if json.Unmarshal([]byte(out), &got) != nil || got.Path != step.path || !got.Uploaded || got.Size != int64(len(data)) ||
					got.SHA != fmt.Sprintf("%x", sha256.Sum256(data)) || got.Same != step.same || got.From != step.from {
					t.Errorf("unexpected receipt: %s", out)
				}
			}
			wantBytes, wantCommits := int64(len(data)), int64(1)
			if step.same {
				wantBytes, wantCommits = 0, 0
			}
			if puts.Load() != 1 || lanes.Load() != wantCommits || writes.Load() != wantBytes || commits.Load() != wantCommits {
				t.Errorf("expected one registration, %d data bytes and %d lanes/commits", wantBytes, wantCommits)
			}
			got, err := os.ReadFile(filepath.Join(base, vmagent.DesktopDir, filepath.FromSlash(step.path)))
			if err != nil || !bytes.Equal(got, data) {
				t.Fatal("published copy", err)
			}
		})
	}
}

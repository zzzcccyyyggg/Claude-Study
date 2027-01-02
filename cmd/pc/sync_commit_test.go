package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/vmproto"
)

func TestSyncCommitWireReceipts(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		backup, ok bool
	}{
		{"empty_object", `{}`, false, true},
		{"backup_only", `{"backup_dir":"$DIR"}`, true, true},
		{"legacy", `{"done":true}`, false, true},
		{"legacy_backup", `{"done":true,"backup_dir":"$DIR"}`, true, true},
		{"false", `{"done":false}`, false, false},
		{"null_done", `{"done":null}`, false, false},
		{"contradiction", `{"done":true,"code":"sync_incomplete"}`, false, false},
		{"plan", `{"done":true,"items":[],"next":0}`, false, false},
		{"invalid_backup", `{"done":true,"backup_dir":"/unexpected"}`, true, false},
		{"no_body", "", false, false},
		{"null_body", "null", false, false},
		{"lost", "", false, false},
		{"refusal", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "demo")
			store := syncStorage{root: t.TempDir(), slot: 1}
			syncTestFile(t, root, "input", []byte("synthetic"))
			var id, dir string
			var operations []string
			reply := func(m proto.Msg) (any, error) {
				var q vmproto.ProjectSyncRequest
				if m.T != "sync.project" || m.Decode(&q) != nil || q.Validate() != nil {
					return nil, errors.New("unexpected request")
				}
				operations = append(operations, q.Op)
				if q.Op == "begin" {
					id = q.ID
				}
				if q.ID != id {
					return nil, errors.New("different transaction")
				}
				switch q.Op {
				case "plan":
					page := vmproto.ProjectSyncResult{Done: true}
					if tc.backup {
						page.Items = []vmproto.ProjectSyncItem{{Kind: "backup", Value: "input"}}
						page.Next = 1
					}
					return page, nil
				case "commit":
					switch tc.name {
					case "no_body":
						return nil, nil
					case "lost":
						return nil, io.EOF
					case "refusal":
						return nil, &remoteError{Code: "sync_incomplete", Msg: "未收齐"}
					}
					if tc.backup {
						dir = "/home/dev/.pc/sync/盖掉之前/20260101T123456Z-" + id
					}
					return json.RawMessage(strings.ReplaceAll(tc.body, "$DIR", dir)), nil
				case "begin", "manifest":
					return struct{}{}, nil
				}
				return nil, fmt.Errorf("unexpected operation %s", q.Op)
			}
			out, err := runSyncControlAt(t, []string{root}, reply, nil, store)
			saved, e := os.ReadFile(store.txPath("demo"))
			if e != nil || len(id) != 32 || strings.Join(operations, " ") != "begin manifest plan commit" {
				t.Fatalf("incorrect operations %v, record=%q, err=%v", operations, saved, e)
			}
			if !tc.ok {
				if err == nil || out != "" || string(saved) != id {
					t.Fatalf("accepted an unconfirmed transaction: %q, %q, %v", saved, out, err)
				}
				return
			}
			var report syncReport
			if err != nil || len(saved) != 0 || json.Unmarshal([]byte(out), &report) != nil || report.Project != "demo" || report.BackupDir != dir ||
				report.DryRun || report.Entries != 1 || report.Needed != 0 || report.Bytes != 0 ||
				(len(report.Backups) > 0) != tc.backup || tc.backup && (len(report.Backups) != 1 || report.Backups[0] != "input") {
				t.Fatalf("valid commit not acknowledged: saved=%q out=%q err=%v", saved, out, err)
			}
			operations, dir = nil, ""
			previous := id
			out, err = runSyncControlOutputAt(t, []string{root}, reply, nil, store, false)
			want := "已同步到 /home/dev/项目/demo，清单 1 项，传输 0 份内容，删除 0 项\n"
			if tc.backup {
				want += "虚拟机里改过的文件已备份到 " + dir + "\n  input\n"
			}
			if err != nil || out != want || previous == id || strings.Join(operations, " ") != "begin manifest plan commit" {
				t.Fatalf("unexpected text or transaction %v, %q, %v", operations, out, err)
			}
		})
	}
}

func TestSyncCommitWrongEnvelope(t *testing.T) {
	for _, tc := range []struct {
		kind string
		id   uint64
	}{
		{"reply", 2}, {"error", 1}, {"progress", 1},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			_ = b.SetDeadline(time.Now().Add(5 * time.Second))
			sent := make(chan error, 1)
			go func() {
				defer b.Close()
				m, err := proto.ReadMsg(b)
				if err == nil && (m.T != "sync.project" || m.ID != 1) {
					err = errors.New("unexpected commit request")
				}
				if err == nil {
					err = proto.WriteMsg(b, proto.Msg{T: tc.kind, ID: tc.id, Body: json.RawMessage("{}")})
				}
				sent <- err
			}()
			c := &client{conn: a}
			call := syncCallProject(c, vmproto.ProjectSyncRequest{Project: "demo", ID: strings.Repeat("a", 32)})
			var result vmproto.ProjectSyncResult
			err := call(vmproto.ProjectSyncRequest{Op: "commit"}, &result)
			if writeErr := <-sent; writeErr != nil || err == nil || result.Done || c.next != 1 {
				t.Fatalf("write=%v commit=%v local=%+v attempts=%d", writeErr, err, result, c.next)
			}
		})
	}
}

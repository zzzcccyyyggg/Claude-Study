package main

import (
	"encoding/json"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/proto"
	"wscompute/vmproto"
)

// Use the real local gateway and the assistant's transaction loop. Only the
// station side of the in-memory link supplies scripted receipts.
func TestZoneSyncCommitReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, raw  string
		backup, ok bool
	}{
		{"empty", `{}`, false, true},
		{"backup", `{"backup_dir":"$DIR"}`, true, true},
		{"legacy", `{"done":true}`, false, true},
		{"legacy_backup", `{"done":true,"backup_dir":"$DIR"}`, true, true},
		{"missing_backup", `{}`, true, false},
		{"unexpected_backup", `{"backup_dir":"$DIR"}`, false, false},
		{"wrong_transaction", `{"backup_dir":"$DIR-x"}`, true, false},
		{"wrong_date", `{"backup_dir":"$BADDATE"}`, true, false},
		{"failed", `{"done":false}`, false, false},
		{"mixed", `{"done":true,"code":"sync_expired"}`, false, false},
		{"missing_body", "", false, false},
		{"null", "null", false, false},
		{"refusal", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSlot()
			s.enableVMFiles()
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			timer := time.AfterFunc(5*time.Second, func() { _ = b.Close() })
			defer timer.Stop()
			attached := make(chan error, 1)
			go func() { attached <- s.gateway.AttachLocal(a) }()
			version, err := proto.Handshake(b, proto.Hello{Role: "station", Min: 1, Max: 1, Caps: s.gateway.State.Caps}, 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			peer := proto.NewSession(b, version, 0, 0)
			defer peer.Close()
			send := func(kind string, id uint64, body any) {
				t.Helper()
				if err := peer.Send(packet(t, kind, id, body)); err != nil {
					t.Fatal(err)
				}
			}
			send("station.status", 0, proto.StationStatus{Tiers: []string{"task", "native"}, VMState: "running"})
			if err := <-attached; err != nil {
				t.Fatal(err)
			}
			defer s.gateway.Close()
			read := func(op, id string) (uint64, string) {
				t.Helper()
				var q vmproto.ProjectSyncRequest
				m, err := peer.Recv()
				if err != nil || m.T != "sync.project" || m.ID == 0 || m.Decode(&q) != nil || q.Validate() != nil ||
					q.Op != op || q.Project != zoneSyncProject || id != "" && q.ID != id {
					t.Fatalf("want %s %s, got %+v (%s), %v", op, id, q, m.T, err)
				}
				return m.ID, q.ID
			}
			type outcome struct {
				v   *pcSyncResult
				err error
			}
			done := make(chan outcome, 1)
			run := func(dry bool) {
				v, err := s.sendPCProject(t.Context(), new(labTask), zoneSyncProject, pcSyncSource{}, dry)
				done <- outcome{v, err}
			}
			go run(false)
			n, id := read("begin", "")
			send("reply", n, struct{}{})
			n, _ = read("plan", id)
			plan := vmproto.ProjectSyncResult{Done: true}
			if tc.backup {
				plan.Items = []vmproto.ProjectSyncItem{{Kind: "backup", Value: "edit.txt"}}
				plan.Next = 1
			}
			send("reply", n, plan)
			n, _ = read("commit", id)
			dir := pcBackupPrefix + "20260416T155900Z-" + id
			switch tc.name {
			case "missing_body":
				send("reply", n, nil)
			case "refusal":
				send("error", n, proto.ErrorBody{Code: "sync_incomplete", Msg: "未收齐"})
			default:
				raw := strings.NewReplacer("$DIR", dir, "$BADDATE", pcBackupPrefix+"20260231T155900Z-"+id).Replace(tc.raw)
				send("reply", n, json.RawMessage(raw))
			}
			result := <-done
			if tc.ok {
				if !tc.backup {
					dir = ""
				}
				if result.err != nil || result.v == nil || result.v.backupDir != dir || s.unfinished != nil ||
					!slices.Equal(result.v.ops, []string{"begin", "plan", "commit"}) {
					t.Fatalf("valid commit not applied: %+v %v pending=%v", result.v, result.err, s.unfinished)
				}
				return
			}
			if result.err == nil || result.v != nil || s.unfinished == nil || s.unfinished.id != id || s.unfinished.project != zoneSyncProject {
				t.Fatalf("ambiguous commit lost: %+v %v pending=%v", result.v, result.err, s.unfinished)
			}
			// A subsequent explicit dry run disposes of the old ID before
			// beginning a distinct transaction. It never repeats commit.
			go run(true)
			n, _ = read("abort", id)
			send("error", n, proto.ErrorBody{Code: "sync_expired", Msg: "旧事务已过期"})
			n, next := read("begin", "")
			if next == id {
				t.Fatal("old transaction reused")
			}
			send("reply", n, struct{}{})
			n, _ = read("plan", next)
			send("reply", n, vmproto.ProjectSyncResult{Done: true})
			n, _ = read("abort", next)
			send("reply", n, struct{}{})
			result = <-done
			if result.err != nil || result.v == nil || s.unfinished != nil ||
				!slices.Equal(result.v.ops, []string{"abort", "begin", "plan", "abort"}) {
				t.Fatalf("failed to recover: %+v %v pending=%v", result.v, result.err, s.unfinished)
			}
		})
	}
}

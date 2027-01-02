package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

// Route the CLI's local control packets through the disk guest. Its build
// output and note edits are independent of the sender's temporary source.
func TestSyncGuestFilesAcrossPlans(t *testing.T) {
	src := filepath.Join(t.TempDir(), "demo")
	state := syncStorage{root: t.TempDir(), slot: 1}
	base := t.TempDir()
	tree := filepath.Join(base, "项目", "demo", "src")
	guest := func(name string) string { return filepath.Join(tree, name) }
	main := syncTestFile(t, src, "src/main.txt", []byte("v1"))
	syncTestFile(t, src, "src/note.txt", []byte("initial"))
	const edit = "note saved while uploading"
	const generated = "guest build output"
	read := func(name, want string) {
		t.Helper()
		if got, err := os.ReadFile(name); err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v", name, got, err)
		}
	}
	for round := 0; round < 3; round++ {
		disk, err := vmagent.OpenDiskProjects(base)
		if err != nil {
			t.Fatal(err)
		}
		if round == 1 {
			if err := os.WriteFile(main, []byte("new version"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		var id string
		var operations []string
		reply := func(m proto.Msg) (any, error) {
			var q vmproto.ProjectSyncRequest
			if m.T != "sync.project" || m.Decode(&q) != nil || q.Project != "demo" || q.Validate() != nil {
				return nil, errors.New("wrong project frame")
			}
			if q.Op == "begin" {
				id = q.ID
			}
			if q.ID != id {
				return nil, errors.New("transaction ID changed")
			}
			operations = append(operations, q.Op)
			r, e := syncDiskResult(disk, q)
			if e == nil && q.Op == "plan" && round == 1 {
				if e = os.WriteFile(guest("note.txt"), []byte(edit), 0600); e == nil {
					e = os.WriteFile(guest("build.log"), []byte(generated), 0600)
				}
			}
			return r, e
		}
		out, err := runSyncControlAt(t, []string{src}, reply, nil, state)
		closeErr := disk.Close()
		var r syncReport
		if err != nil || closeErr != nil || json.Unmarshal([]byte(out), &r) != nil || r.Project != "demo" || r.Entries != 3 || len(r.Deletes) != 0 || r.DryRun {
			t.Fatalf("round %d result=%s error=%v close=%v", round, out, err, closeErr)
		}
		saved, err := os.ReadFile(state.txPath("demo"))
		if err != nil || len(saved) != 0 || len(operations) < 4 || operations[len(operations)-1] != "commit" || slices.Contains(operations, "abort") {
			t.Fatal(operations, string(saved), err)
		}
		switch round {
		case 0:
			if r.Needed != 2 || len(r.Backups) != 0 || r.BackupDir != "" {
				t.Fatal(r)
			}
			read(guest("main.txt"), "v1")
		case 1:
			if r.Needed != 1 || r.Bytes != int64(len("new version")) || len(r.Backups) != 0 || r.BackupDir != "" {
				t.Fatal(r)
			}
			read(guest("main.txt"), "new version")
			read(guest("note.txt"), edit)
			read(guest("build.log"), generated)
		case 2:
			dir, ok := strings.CutPrefix(r.BackupDir, "/home/dev/")
			if r.Needed != 1 || r.Bytes != int64(len("initial")) || !slices.Equal(r.Backups, []string{"src/note.txt"}) ||
				!ok || !filepath.IsLocal(dir) || !strings.HasPrefix(dir, ".pc/sync/盖掉之前/") || !strings.HasSuffix(dir, "-"+id) {
				t.Fatal(r)
			}
			read(filepath.Join(base, filepath.FromSlash(dir), "src", "note.txt"), edit)
			read(guest("note.txt"), "initial")
			read(guest("build.log"), generated)
		}
	}
}

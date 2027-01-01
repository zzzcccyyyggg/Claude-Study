package vmagent

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"wscompute/vmproto"
)

func TestToolArchiveRemoveCommitAndReopen(t *testing.T) {
	base := t.TempDir()
	var want toolReceipts
	run := func(t *testing.T, j *LocalJobs, expected string) {
		t.Helper()
		job, err := j.toolchain(vmproto.ToolchainRequest{Op: "rm", Tool: removeTestID})
		if err != nil {
			t.Fatal(err)
		}
		text, exit := readAll(t, j, job.ID)
		if exit.Code != 0 || text != expected+"\n" || job.State != "done" {
			t.Fatal(text, exit.Code, job.State)
		}
	}
	check := func(t *testing.T, root *os.Root) {
		t.Helper()
		got, err := readReceipts(root)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v want %+v (%v)", got, want, err)
		}
		for _, name := range []string{removeTestTree, "tools/" + archiveRemovalDir} {
			if _, err := root.Lstat(name); !os.IsNotExist(err) {
				t.Fatalf("remaining entry %s: %v", name, err)
			}
		}
		checkRemoveTestFile(t, root, "tools/java-21/bin/fixture", "java@21")
	}
	t.Run("remove", func(t *testing.T) {
		j, root := openRemoveTestJobs(t, base, new(LinuxToolchainRunner))
		run(t, j, removeTestID+" 未安装")
		if _, err := root.Lstat("tools"); !os.IsNotExist(err) {
			t.Fatal("created tools for a missing install")
		}
		want = seedRemoveTestTree(t, root)
		want.Tools = want.Tools[1:]
		if err := root.Symlink("fixture", removeTestTree+"/bin/alias"); err != nil {
			t.Fatal(err)
		}
		run(t, j, "已移除 "+removeTestID+" 1.19.13")
		check(t, root)
	})
	t.Run("reopen", func(t *testing.T) {
		j, root := openRemoveTestJobs(t, base, new(LinuxToolchainRunner))
		check(t, root)
		before, err := root.Lstat(offlineToolFile)
		if err != nil {
			t.Fatal(err)
		}
		run(t, j, removeTestID+" 未安装")
		after, err := root.Lstat(offlineToolFile)
		if err != nil || !sameToolFile(before, after) {
			t.Fatal("second removal rewrote receipts")
		}
		check(t, root)
	})
}

func TestToolArchiveRemoveConcurrent(t *testing.T) {
	base := t.TempDir()
	first, root := openRemoveTestJobs(t, base, new(LinuxToolchainRunner))
	second, _ := openRemoveTestJobs(t, base, new(LinuxToolchainRunner))
	seedRemoveTestTree(t, root)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	type result struct {
		text string
		code int
	}
	done := make(chan result, 2)
	start := make(chan struct{})
	for _, job := range []*LocalJobs{first, second} {
		go func() {
			<-start
			text, code := job.toolsWithRunner(ctx, job.toolRunner, vmproto.ToolchainRequest{Op: "rm", Tool: removeTestID})
			done <- result{text, code}
		}()
	}
	close(start)
	a, b := <-done, <-done
	seen := map[result]bool{a: true, b: true}
	if !seen[result{"已移除 " + removeTestID + " 1.19.13", 0}] || !seen[result{removeTestID + " 未安装", 0}] {
		t.Fatalf("overlapping removals: %+v %+v", a, b)
	}
	state, err := readReceipts(root)
	if err != nil || len(state.Tools) != 1 || state.Tools[0].ID != "java@21" {
		t.Fatal("remaining receipts", state, err)
	}
	checkRemoveTestFile(t, root, "tools/java-21/bin/fixture", "java@21")
}

// Exercise the checkpoint just after the rename without relying on a
// scheduler race or exposing a test hook in the real remover.
type afterArchiveMove struct {
	context.Context
	root *os.Root
	once sync.Once
	run  func()
}

func (c *afterArchiveMove) Err() error {
	if _, err := c.root.Lstat("tools/" + archiveRemovalDir + "/removed"); err == nil {
		c.once.Do(c.run)
	}
	return c.Context.Err()
}

func TestToolArchiveRemoveRollback(t *testing.T) {
	for _, mode := range []string{"canceled before start", "canceled while locked", "canceled after rename", "receipt save failed", "receipt concurrently replaced"} {
		t.Run(mode, func(t *testing.T) {
			runner := new(LinuxToolchainRunner)
			j, root := openRemoveTestJobs(t, t.TempDir(), runner)
			state := seedRemoveTestTree(t, root)
			before, err := root.Lstat(removeTestTree)
			if err != nil {
				t.Fatal(err)
			}
			record, err := root.ReadFile(offlineToolFile)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			observed := false
			probe := &afterArchiveMove{Context: ctx, root: root, run: func() { observed = true; cancel() }}
			want := "取消"
			switch mode {
			case "canceled before start":
				cancel()
			case "canceled while locked":
				tools, err := root.OpenRoot("tools")
				if err != nil {
					t.Fatal(err)
				}
				defer tools.Close()
				release, err := lockArchiveTools(ctx, tools)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, 50*time.Millisecond)
				defer stop()
			case "canceled after rename":
				ctx = probe
			case "receipt concurrently replaced":
				probe.run = func() {
					observed = true
					state.Base = append(state.Base, "git")
					if err := saveReceipts(root, state); err != nil {
						t.Fatal(err)
					}
					record, err = root.ReadFile(offlineToolFile)
					if err != nil {
						t.Fatal(err)
					}
				}
				ctx = probe
				want = "已变化"
			case "receipt save failed":
				if os.Geteuid() == 0 {
					t.Skip("requires unprivileged directory permissions")
				}
				// tools remains writable. Only the sibling receipt staging file
				// is denied, after the target has moved into the transaction.
				if err = root.Chmod(".", 0500); err != nil {
					t.Fatal(err)
				}
				defer root.Chmod(".", 0700)
				want = "记录未能更新"
			}
			text, code := j.toolsWithRunner(ctx, runner, vmproto.ToolchainRequest{Op: "rm", Tool: removeTestID})
			if code == 0 || !strings.Contains(text, want) {
				t.Fatal(text, code)
			}
			if ctx == probe && !observed {
				t.Fatal("transaction never reached removed")
			}
			after, err := root.Lstat(removeTestTree)
			if err != nil || !os.SameFile(before, after) {
				t.Fatalf("original tree missing after rollback: %v", err)
			}
			checkRemoveTestFile(t, root, offlineToolFile, string(record))
			checkRemoveTestFile(t, root, removeTestTree+"/bin/fixture", removeTestID)
			if _, err = root.Lstat("tools/" + archiveRemovalDir); !os.IsNotExist(err) {
				t.Fatal("transaction left behind", err)
			}
		})
	}
}

func TestToolArchiveRemoveRejectUntrustedTree(t *testing.T) {
	for _, mode := range []string{
		"orphan", "missing tree", "missing receipt", "invalid id", "invalid version", "invalid checksum",
		"tools link", "target link", "receipt link", "receipt hardlink", "cache link", "cache hardlink",
		"writable tools", "writable target", "writable receipt", "public root", "prior transaction", "transaction link",
	} {
		t.Run(mode, func(t *testing.T) {
			j, root := openRemoveTestJobs(t, t.TempDir(), new(LinuxToolchainRunner))
			state := seedRemoveTestTree(t, root)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			const receipt = removeTestTree + "/" + toolReceiptFile
			const tx = "tools/" + archiveRemovalDir
			target := removeTestTree
			switch mode {
			case "orphan":
				state.Tools = state.Tools[1:]
				must(saveReceipts(root, state))
			case "missing tree":
				target = "tools/elsewhere"
				must(root.Rename(removeTestTree, target))
			case "missing receipt":
				must(root.Remove(receipt))
			case "invalid id", "invalid checksum", "invalid version":
				item := state.Tools[0]
				switch mode {
				case "invalid id":
					item.ID = "go@1.20"
				case "invalid checksum":
					item.SHA256 = strings.Repeat("b", 64)
				case "invalid version":
					item.Version = "1.19.14"
				}
				b, err := json.Marshal(item)
				must(err)
				must(root.WriteFile(receipt, b, 0600))
			case "tools link":
				must(root.Rename("tools", "real"))
				must(root.Symlink("real", "tools"))
			case "target link":
				must(root.Rename(removeTestTree, "tools/real"))
				must(root.Symlink("real", removeTestTree))
			case "receipt link":
				must(root.Rename(receipt, removeTestTree+"/real"))
				must(root.Symlink("real", receipt))
			case "receipt hardlink":
				must(root.Link(receipt, "tools/other"))
			case "cache link":
				must(root.Rename(offlineToolFile, "other"))
				must(root.Symlink("other", offlineToolFile))
			case "cache hardlink":
				must(root.Link(offlineToolFile, "other"))
			case "writable tools":
				must(root.Chmod("tools", 0770))
			case "writable target":
				must(root.Chmod(target, 0770))
			case "writable receipt":
				must(root.Chmod(receipt, 0660))
			case "public root":
				must(root.Chmod(".", 0755))
			case "prior transaction":
				must(root.Mkdir(tx, 0700))
				must(root.WriteFile(tx+"/removed", []byte("preserve"), 0600))
			case "transaction link":
				must(root.Symlink("java-21", tx))
			}
			original, err := root.ReadFile(offlineToolFile)
			must(err)
			if text, code := j.tools(vmproto.ToolchainRequest{Op: "rm", Tool: removeTestID}); code == 0 {
				t.Fatal("unsafe removal accepted", text)
			}
			checkRemoveTestFile(t, root, target+"/bin/fixture", removeTestID)
			checkRemoveTestFile(t, root, "tools/java-21/bin/fixture", "java@21")
			checkRemoveTestFile(t, root, offlineToolFile, string(original))
			if mode == "prior transaction" {
				checkRemoveTestFile(t, root, tx+"/removed", "preserve")
			}
		})
	}
}

func TestToolArchiveRemoveRejectOtherRoot(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	seedRemoveTestTree(t, root)
	if text, code := new(LinuxToolchainRunner).removeArchive(t.Context(), root, removeTestID); code == 0 {
		t.Fatal("wrong root accepted", text)
	}
	checkRemoveTestFile(t, root, removeTestTree+"/bin/fixture", removeTestID)
}

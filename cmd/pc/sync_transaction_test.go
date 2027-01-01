package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"wscompute/proto"
	"wscompute/vmagent"
	"wscompute/vmproto"
)

func TestSyncTransactionIsolationAndLock(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", base)
	old := oneShotStation.Swap(1)
	defer oneShotStation.Store(old)
	first := syncStorageFor(&client{route: defaultGate})
	tx, err := first.acquire("demo")
	if err != nil {
		t.Fatal(err)
	}
	defer tx.close()
	if first.txPath("demo") != filepath.Join(base, "pc", "sync-tx", "demo.json") {
		t.Fatal("station 1 name")
	}
	if err := tx.save(strings.Repeat("a", 32)); err != nil {
		t.Fatal(err)
	}
	if duplicate, err := first.acquire("demo"); err == nil {
		duplicate.close()
		t.Fatal("second writer accepted")
	}
	for _, sc := range []struct {
		slot                 int
		route, project, leaf string
	}{
		{2, stationSocketPath(defaultGate, 2), "demo", "demo@2.json"},
		{3, stationSocketPath(defaultGate, 3), "demo", "demo@3.json"},
		{1, defaultGate, "another", "another.json"},
		{1, filepath.Join(base, "fixture.sock"), "demo", "demo.json"},
	} {
		oneShotStation.Store(int32(sc.slot))
		store := syncStorageFor(&client{route: sc.route})
		if filepath.Base(store.txPath(sc.project)) != sc.leaf {
			t.Fatal("wrong cache key")
		}
		other, e := store.acquire(sc.project)
		if e != nil {
			t.Fatal(e)
		}
		value, e := other.previous()
		other.close()
		if e != nil || value != "" {
			t.Fatal("cross-station transaction leak")
		}
	}
	record, err := os.ReadFile(first.txPath("demo"))
	if err != nil || string(record) != strings.Repeat("a", 32) {
		t.Fatalf("saved record %q, %v", record, err)
	}
}

func TestSyncTransactionRejectsUnsafeFiles(t *testing.T) {
	s := syncStorage{root: t.TempDir(), slot: 1}
	name := s.txPath("demo")
	testDir := filepath.Dir(name)
	if err := os.MkdirAll(testDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(strings.Repeat("a", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(testDir, "other")
	if err := os.Link(name, alias); err != nil {
		t.Fatal(err)
	}
	reject := func() {
		t.Helper()
		if tx, err := s.acquire("demo"); err == nil {
			tx.close()
			t.Fatal("unsafe transaction file accepted")
		}
	}
	reject()
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(name, 0644); err != nil {
			t.Fatal(err)
		}
		reject()
		if err := os.Chmod(name, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(name, alias); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(alias, name); err != nil {
			t.Fatal(err)
		}
		reject()
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range []string{strings.Repeat("a", 32) + "\n", strings.Repeat("X", 32), strings.Repeat("1", 31), strings.Repeat("b", 33)} {
		if err := os.WriteFile(name, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		tx, err := s.acquire("demo")
		if err != nil {
			t.Fatal(err)
		}
		id, err := tx.previous()
		tx.close()
		if err != nil || id != "" {
			t.Fatalf("invalid record accepted: %q", raw)
		}
	}
}

func syncDiskResult(d *vmagent.DiskProjects, q vmproto.ProjectSyncRequest) (any, error) {
	reply, err := d.Apply(q)
	if errors.Is(err, vmagent.ErrExpired) {
		return nil, &remoteError{Code: "sync_expired", Msg: "expired"}
	}
	var remote *vmproto.Error
	if errors.As(err, &remote) {
		return nil, &remoteError{Code: remote.Code, Msg: remote.Msg}
	}
	if err != nil {
		return nil, &remoteError{Code: "sync", Msg: err.Error()}
	}
	return reply, nil
}

func TestSyncRecoveryAfterGuestEdit(t *testing.T) {
	root := filepath.Join(t.TempDir(), "demo")
	s := syncStorage{root: t.TempDir(), slot: 2}
	base := t.TempDir()
	disk, err := vmagent.OpenDiskProjects(base)
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	local := syncTestFile(t, root, "input", []byte("version one"))
	guest := filepath.Join(base, "项目", "demo", "input")
	var interrupted string
	for round := 0; round < 3; round++ {
		if round == 1 {
			if err := os.WriteFile(local, []byte("version two"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		var ops []string
		var current string
		var backup string
		reply := func(m proto.Msg) (any, error) {
			var q vmproto.ProjectSyncRequest
			if m.T != "sync.project" || m.Decode(&q) != nil {
				return nil, errors.New("unexpected frame")
			}
			ops = append(ops, q.Op)
			if q.Op == "begin" {
				current = q.ID
				saved, e := os.ReadFile(s.txPath("demo"))
				if e != nil || string(saved) != q.ID || current == interrupted {
					return nil, errors.New("begin before fresh durable transaction id")
				}
			} else if q.Op == "abort" && q.ID != interrupted {
				return nil, errors.New("wrong cleanup id")
			}
			value, e := syncDiskResult(disk, q)
			if round == 1 && q.Op == "plan" && e == nil {
				e = os.WriteFile(guest, []byte("edited after plan"), 0600)
			}
			if q.Op == "commit" && e == nil {
				backup = value.(vmproto.ProjectSyncResult).BackupDir
			}
			return value, e
		}
		_, err := runSyncControlAt(t, []string{root}, reply, nil, s)
		record, readErr := os.ReadFile(s.txPath("demo"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if round == 1 {
			interrupted = current
			content, e := os.ReadFile(guest)
			if err == nil || !strings.Contains(err.Error(), "又有变化") && !strings.Contains(err.Error(), "制定同步计划后发生变化") || e != nil || string(content) != "edited after plan" ||
				string(record) != current || !disk.SyncActive() || !slices.Equal(ops, []string{"begin", "manifest", "plan", "blob", "commit"}) {
				t.Fatalf("conflict: %v %q %v", ops, record, err)
			}
			continue
		}
		if err != nil || len(record) != 0 || disk.SyncActive() {
			t.Fatalf("round %d: %v %q %v", round, ops, record, err)
		}
		if round == 2 {
			if !slices.Equal(ops, []string{"abort", "begin", "manifest", "plan", "blob", "commit"}) {
				t.Fatalf("recovery order %v", ops)
			}
			rel, ok := strings.CutPrefix(backup, "/home/dev/")
			if !ok || !filepath.IsLocal(rel) {
				t.Fatal("unexpected backup directory")
			}
			got, e := os.ReadFile(filepath.Join(base, filepath.FromSlash(rel), "input"))
			if e != nil || string(got) != "edited after plan" {
				t.Fatalf("lost edited content %q %v", got, e)
			}
			got, e = os.ReadFile(guest)
			if e != nil || string(got) != "version two" {
				t.Fatalf("retry not applied %q %v", got, e)
			}
		}
	}
}

func TestSyncRecoveryAfterLostReply(t *testing.T) {
	for _, stage := range []string{"begin", "plan", "blob", "commit", "abort"} {
		t.Run(stage, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "demo")
			s := syncStorage{root: t.TempDir(), slot: 1}
			syncTestFile(t, root, "input", []byte("synthetic"))
			disk, err := vmagent.OpenDiskProjects(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer disk.Close()
			var lost string
			for round := 0; round < 2; round++ {
				var ops []string
				reply := func(m proto.Msg) (any, error) {
					var q vmproto.ProjectSyncRequest
					if m.Decode(&q) != nil {
						return nil, errors.New("bad request")
					}
					ops = append(ops, q.Op)
					if round == 1 && (len(ops) == 1 && (q.Op != "abort" || q.ID != lost) || q.Op == "begin" && q.ID == lost) {
						return nil, errors.New("wrong recovery id")
					}
					r, e := syncDiskResult(disk, q)
					if e == nil && round == 0 && q.Op == stage {
						lost = q.ID
						return nil, io.EOF
					}
					return r, e
				}
				args := []string{root}
				if stage == "abort" && round == 0 {
					args = append(args, "--试运行")
				}
				_, err := runSyncControlAt(t, args, reply, nil, s)
				b, e := os.ReadFile(s.txPath("demo"))
				if e != nil {
					t.Fatal(e)
				}
				if round == 0 {
					if pcExitCode(err) != 3 || lost == "" || string(b) != lost || ops[len(ops)-1] != stage {
						t.Fatalf("lost reply %v, record %q: %v", ops, b, err)
					}
				} else if err != nil || len(b) != 0 || len(ops) < 3 || ops[0] != "abort" || ops[1] != "begin" || disk.SyncActive() ||
					stage == "commit" && slices.Contains(ops, "blob") {
					t.Fatalf("retry %v record %q: %v", ops, b, err)
				}
			}
		})
	}
}

func TestSyncRecoveryPreservesUnresolvedID(t *testing.T) {
	root := filepath.Join(t.TempDir(), "demo")
	s := syncStorage{root: t.TempDir(), slot: 1}
	syncTestFile(t, root, "input", []byte("test"))
	tx, err := s.acquire("demo")
	if err != nil {
		t.Fatal(err)
	}
	previous := strings.Repeat("a", 32)
	if err = tx.save(previous); err != nil {
		t.Fatal(err)
	}
	tx.close()
	for _, refusal := range []proto.Msg{
		pcReply("error", `{"code":"busy","msg":"另一项项目同步正在进行"}`),
		pcReply("error", `{"code":"denied"}`),
		pcReply("error", `{"code":"expired"}`),
		pcReply("error", `{"code":"sync_expired","done":true}`),
		pcReply("error", `{"code":"denied","code":"sync_expired"}`),
		{T: "disconnect"},
	} {
		r := syncTestRoute(s.slot)
		f := pcFixture{t: t, replies: []proto.Msg{syncReadyReply("running"), refusal}}
		c, e := f.dial(r.path(r.target))
		if e != nil {
			t.Fatal(e)
		}
		e = r.runSyncAt(c, []string{root}, true, s)
		c.close()
		calls := f.verify()
		b, readErr := os.ReadFile(s.txPath("demo"))
		if readErr != nil || e == nil || len(calls) != 2 || calls[0]["t"] != "status" || calls[1]["t"] != "sync.project" || string(b) != previous {
			t.Fatalf("unresolved cleanup changed state: %v %v %q", calls, e, b)
		}
	}
}

func TestSyncInterruptKeepsUnconfirmedID(t *testing.T) {
	root := filepath.Join(t.TempDir(), "demo")
	syncTestFile(t, root, "input", []byte("fixture"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := syncStorage{root: t.TempDir(), slot: 1, ctx: ctx}
	var id string
	_, err := runSyncControlAt(t, []string{root}, func(m proto.Msg) (any, error) {
		var q vmproto.ProjectSyncRequest
		if m.Decode(&q) != nil || q.Op != "begin" {
			return nil, errors.New("unexpected interrupt request")
		}
		id = q.ID
		cancel()
		return nil, io.EOF
	}, nil, s)
	b, readErr := os.ReadFile(s.txPath("demo"))
	if pcExitCode(err) != 130 || id == "" || readErr != nil || string(b) != id {
		t.Fatalf("interrupt: %v, saved %q, read %v", err, b, readErr)
	}
	if syncOffline(&os.PathError{Op: "open", Path: "synthetic", Err: os.ErrPermission}) {
		t.Fatal("local file error reported as offline")
	}
}

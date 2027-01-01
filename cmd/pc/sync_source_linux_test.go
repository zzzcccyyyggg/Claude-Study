package main

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"wscompute/station"
	"wscompute/vmproto"
)

func TestSyncLinuxSpecialFiles(t *testing.T) {
	for _, kind := range []string{"fifo", "socket", "link", "parent-link", "ignore-link"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			view := filepath.Join(base, "view")
			outside := syncTestFile(t, base, "outside/value", []byte("synthetic"))
			syncTestFile(t, view, "regular", []byte("ok"))
			name := filepath.Join(view, "other")
			var err error
			switch kind {
			case "fifo":
				err = syscall.Mkfifo(name, 0600)
			case "socket":
				fd, e := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
				if e != nil {
					t.Fatal(e)
				}
				defer syscall.Close(fd)
				err = syscall.Bind(fd, &syscall.SockaddrUnix{Name: name})
			case "link":
				err = os.Symlink(outside, name)
			case "parent-link":
				parent := filepath.Join(base, "alias")
				err = os.Symlink(base, parent)
				view = filepath.Join(parent, "view")
			case "ignore-link":
				err = os.Symlink(outside, filepath.Join(view, ".pcignore"))
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := buildLocalSyncProject(view, false); err == nil {
				t.Fatalf("accepted %s", kind)
			}
		})
	}
}

func TestSyncLinuxDetectsRestoredTimestampAndMode(t *testing.T) {
	root := t.TempDir()
	path := syncTestFile(t, root, "input", []byte("abc"))
	src, err := buildLocalSyncProject(root, false)
	if err != nil {
		t.Fatal(err)
	}
	stamp := src.files[0].info.ModTime()
	time.Sleep(2 * time.Millisecond)
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if err := verifySyncSources(src.files); err == nil {
		t.Fatal("changed inode metadata not detected")
	}
}

func TestSyncLinuxPinnedRoute(t *testing.T) {
	// The optional RAM guest exercises the real Unix attachment code. The
	// socket and every source path are temporary and guest-local.
	if os.Getenv("PC_SYNC_RAM_TEST") != "1" {
		t.Skip("requires the disposable Linux guest")
	}
	dir := t.TempDir()
	body := bytes.Repeat([]byte("Y"), vmproto.MaxSyncInline+1)
	path := syncTestFile(t, dir, "input", body)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := scanSyncFile(path, info, false)
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "gate-2.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_ = listener.SetDeadline(time.Now().Add(10 * time.Second))
	g := syncLaneFixture{t: t, data: body, grant: syncPutReply{Xfer: "synthetic", Conns: 1, Chunk: station.ChunkSize}}
	g.wg.Go(func() {
		conn, err := listener.AcceptUnix()
		if err != nil {
			t.Errorf("expected a connection on the original route: %v", err)
			return
		}
		g.serve(conn, 0)
	})
	c := &client{route: socket}
	t.Setenv("PC_SOCKET", filepath.Join(dir, "unselected.sock"))
	err = b.sendLarge(c, func() (syncPutReply, error) { return g.grant, nil })
	_ = listener.Close()
	g.wg.Wait()
	if err != nil || g.commits != 1 || len(g.chunks) != 1 {
		t.Fatalf("pinned transfer: %v, chunks=%v commits=%d", err, g.chunks, g.commits)
	}
}

func TestSyncLinuxScanCache(t *testing.T) {
	s := syncStorage{root: t.TempDir(), slot: 1}
	root := filepath.Join(t.TempDir(), "demo")
	path := syncTestFile(t, root, "input", []byte("old"))
	scan := func(where string, hit bool) syncBlob {
		t.Helper()
		src, err := buildCachedSyncProject(where, false, s)
		if err != nil || len(src.files) != 1 || src.files[0].cacheHit != hit {
			t.Fatalf("scan %s hit=%t: %+v %v", where, hit, src.files, err)
		}
		return src.files[0]
	}
	first := scan(root, false)
	s.slot = 3
	scan(root, true)
	cache := s.scanPath("demo")
	body, err := os.ReadFile(cache)
	var actual syncScanCache
	if err != nil || json.Unmarshal(body, &actual) != nil || actual.Root != root || len(actual.Files) != 1 {
		t.Fatalf("cache %q: %v", body, err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	v := st.Sys().(*syscall.Stat_t)
	expected, _ := json.Marshal([]any{[]any{v.Dev, v.Ino, v.Ctim.Nano(), v.Mtim.Nano(), v.Size, v.Mode, v.Nlink}, first.hash})
	if !bytes.Equal(actual.Files["input"], expected) {
		t.Fatalf("wrong stamp %s, expected %s", actual.Files["input"], expected)
	}
	// Use the same inode and metadata through another project root. A
	// basename match alone is insufficient for reusing this digest.
	other := filepath.Join(t.TempDir(), "demo")
	if err := os.Rename(root, other); err != nil {
		t.Fatal(err)
	}
	scan(other, false)
	scan(other, true)
	if err := os.Rename(other, root); err != nil {
		t.Fatal(err)
	}
	scan(root, false)
	time.Sleep(3 * time.Millisecond)
	if err := os.WriteFile(path, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	current := scan(root, false)
	if first.hash == current.hash {
		t.Fatal("restored mtime reused old contents")
	}
	if err := os.WriteFile(cache, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	scan(root, false)
	scan(root, true)
	if err := os.Chmod(cache, 0644); err != nil {
		t.Fatal(err)
	}
	scan(root, false)
	scan(root, true)
	b, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.Replace(b, []byte(current.hash), []byte(strings.Repeat("0", 64)), 1)
	if err := os.WriteFile(cache, b, 0600); err != nil {
		t.Fatal(err)
	}
	poisoned := scan(root, true)
	if err := verifySyncSources([]syncBlob{poisoned}); err == nil {
		t.Fatal("cache data bypassed independent content checks")
	}
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	scan(root, false)
}

func TestSyncLinuxCacheMustBeRegular(t *testing.T) {
	s := syncStorage{root: t.TempDir(), slot: 1}
	path := s.txPath("demo")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	if tx, err := s.acquire("demo"); err == nil {
		tx.close()
		t.Fatal("accepted FIFO as transaction file")
	}
}

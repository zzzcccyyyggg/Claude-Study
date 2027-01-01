package wxbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func requireStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func TestPauseStoreCompatibility(t *testing.T) {
	dir := t.TempDir()
	s := requireStore(t, dir)
	if err := s.Save("modeseq.json", map[string]int{"seq": 74}); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("pause.json", map[string]bool{"manual": true}); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		if paused, err := s.Paused(); err != nil || paused != want {
			t.Fatal("unexpected pause state", paused, err)
		}
	}
	check(true)
	if err := s.SetPaused(false); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := s.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	check(true)
	marker := filepath.Join(dir, "pause")
	if err := os.WriteFile(marker, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPaused(true); err != nil {
		t.Fatal(err)
	}
	if raw, err := s.ReadBytes("pause"); err != nil || string(raw) != "keep" {
		t.Fatal("repeated flag creation changed the file", string(raw), err)
	}
	if err := s.Save("pause.json", map[string]bool{"manual": true}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPaused(false); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPaused(true); !errors.Is(err, os.ErrClosed) {
		t.Fatal("closed store changed", err)
	}
	s = requireStore(t, dir)
	check(false)
	if raw, err := s.ReadBytes("modeseq.json"); err != nil || string(raw) != `{"seq":74}` {
		t.Fatal("lost the administrator sequence", string(raw), err)
	}
}

func TestPauseStoreRefusesWrongRecord(t *testing.T) {
	s := requireStore(t, t.TempDir())
	if err := s.Save("pause", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPaused(false); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal("removed a JSON record as a pause flag", err)
	}
	if raw, err := s.ReadBytes("pause"); err != nil || string(raw) != "true" {
		t.Fatal(raw, err)
	}
}

func TestStoreRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "synthetic", "private")
	s := requireStore(t, dir)
	if !s.Created() {
		t.Fatal("new store was not marked as created")
	}
	var result struct{ Text string }
	if err := s.Load("zones.json", &result); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := s.Save("zones.json", map[string]string{"text": "initial"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("zones.json", map[string]string{"text": "第二版"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("zones.json", make(chan int)); err == nil {
		t.Fatal("marshaled channel")
	}
	if err := s.WriteText("held.txt", "synthetic"); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteBytes("held.txt", nil); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if err := s.Save("held.txt", 1); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if err := s.WriteBytes("zones.json", nil); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if err := s.WriteBytes("bytes.bin", []byte{0, 255, 10}); err != nil {
		t.Fatal(err)
	}
	if other, err := OpenStore(dir); !errors.Is(err, ErrStoreBusy) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("second owner: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("zones.json", nil); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
	if err := s.Load("zones.json", &result); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
	reopened := requireStore(t, dir)
	if !s.Created() || reopened.Created() {
		t.Fatal("initialization flag changed")
	}
	if err := reopened.Load("zones.json", &result); err != nil || result.Text != "第二版" {
		t.Fatal(result, err)
	}
	if raw, err := reopened.ReadBytes("bytes.bin"); err != nil || !bytes.Equal(raw, []byte{0, 255, 10}) {
		t.Fatal(raw, err)
	}
	if raw, err := reopened.ReadBytes("held.txt"); err != nil || string(raw) != "synthetic" {
		t.Fatal(raw, err)
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{"", storeMarker, storeIndex, "held.txt", "zones.json", "bytes.bin"} {
			want := os.FileMode(0600)
			if name == "" {
				want = 0700
			}
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil || info.Mode().Perm() != want {
				t.Fatal(name, info, err)
			}
		}
	}
}

func TestStoreMissingOnReopen(t *testing.T) {
	dir := t.TempDir()
	s := requireStore(t, dir)
	if !s.Created() {
		t.Fatal("empty dedicated directory should be fresh")
	}
	if err := s.Save("zones.json", 7); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "zones.json")); err != nil {
		t.Fatal(err)
	}
	reopened := requireStore(t, dir)
	var value int
	if reopened.Created() || !errors.Is(reopened.Load("zones.json", &value), os.ErrNotExist) {
		t.Fatal("missing old state was treated as a new store")
	}
	if err := os.WriteFile(filepath.Join(dir, storeIndex), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Save("zones.json", 8); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal(err)
	}
	reopened.Close()
	if other, err := OpenStore(dir); err == nil {
		other.Close()
		t.Fatal("reopened damaged index")
	}
}

func TestStoreRefusesForeignEntries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "zones.json")
	if err := os.WriteFile(path, []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if s, err := OpenStore(dir); err == nil {
		s.Close()
		t.Fatal("claimed foreign directory")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "unrelated" {
		t.Fatal(err)
	}
	dir = t.TempDir()
	s := requireStore(t, dir)
	if err := s.Save("zones.json", 42); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "extra.json"), []byte("foreign"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("zones.json", 99); err == nil {
		t.Fatal("ignored foreign file")
	}
	if err := s.Save("extra.json", 99); err == nil {
		t.Fatal("overwrote foreign file")
	}
	s.Close()
	if s, err := OpenStore(dir); err == nil {
		s.Close()
		t.Fatal("reopened mixed directory")
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "zones.json")); err != nil || string(raw) != "42" {
		t.Fatal(string(raw), err)
	}
}

func TestStoreNamesAndLinks(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "explicit")
	s := requireStore(t, dir)
	for _, bad := range []string{"", "..", ".", "/x", "..\\x", "../x", "nested/file", "nested\\file", "a:b", "NUL", "com1.json", "name.", "a\x00b", storeMarker, storeIndex, s.tmp} {
		if err := s.Save(bad, 1); err == nil {
			t.Errorf("accepted %q", bad)
		}
		if _, err := s.ReadBytes(bad); err == nil {
			t.Errorf("read %q", bad)
		}
	}
	for _, bad := range []string{"", ".", "..", parent + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "unsafe"} {
		if badStore, err := OpenStore(bad); err == nil {
			badStore.Close()
			t.Fatalf("accepted %q", bad)
		}
	}
	if err := s.Save("state.json", 1); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("State.json", 2); err == nil {
		t.Fatal("case alias")
	}
	path := filepath.Join(dir, "state.json")
	link := filepath.Join(parent, "shared.json")
	if err := os.Link(path, link); err != nil {
		t.Skip("hard links unavailable", err)
	}
	if err := s.Save("state.json", 2); err == nil {
		t.Fatal("accepted hardlink")
	}
	if _, err := s.ReadBytes("state.json"); err == nil {
		t.Fatal("read hardlink")
	}
	s.Close()
	if outsider, err := OpenStore(dir); err == nil {
		outsider.Close()
		t.Fatal("reopened hardlink")
	}
}

func TestStoreConcurrentJSON(t *testing.T) {
	dir := t.TempDir()
	s := requireStore(t, dir)
	if err := s.Save("snapshot.json", []int{0, 0}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 1; i <= 12; i++ {
		wg.Go(func() {
			if err := s.Save("snapshot.json", []int{i, i}); err != nil {
				t.Error(err)
			}
			var out []int
			if err := s.Load("snapshot.json", &out); err != nil || len(out) != 2 || out[0] != out[1] {
				t.Error(out, err)
			}
		})
	}
	wg.Wait()
	raw, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
	if err != nil || !json.Valid(raw) {
		t.Fatal(string(raw), err)
	}
	if err := os.WriteFile(filepath.Join(dir, s.tmp), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	s.Close()
	fresh := requireStore(t, dir)
	got, err := fresh.ReadBytes("snapshot.json")
	if err != nil || !bytes.Equal(raw, got) {
		t.Fatal(string(got), err)
	}
	if _, err = os.Stat(filepath.Join(dir, s.tmp)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "snapshot.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	var val []int
	if err = fresh.Load("snapshot.json", &val); !errors.Is(err, ErrStoreCorrupt) {
		t.Fatal(fmt.Sprint(val), err)
	}
}

func TestStoreSymlinks(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	dir := filepath.Join(base, "link")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dir); err != nil {
		t.Skip("symbolic links unavailable", err)
	}
	for _, p := range []string{dir, filepath.Join(dir, "nested")} {
		if s, err := OpenStore(p); err == nil {
			s.Close()
			t.Fatal("opened linked directory")
		}
	}
	if children, err := os.ReadDir(target); err != nil || len(children) != 0 {
		t.Fatal(err)
	}
	s := requireStore(t, target)
	if err := s.Save("message.json", 1); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(target, "message.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(storeMarker, path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadBytes("message.json"); err == nil {
		t.Fatal("read linked record")
	}
	if err := s.Save("message.json", 2); err == nil {
		t.Fatal("replaced linked record")
	}
}

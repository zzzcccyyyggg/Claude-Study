package wxbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func privateBridgeStore(t *testing.T, root string) *BridgeStore {
	t.Helper()
	b, err := OpenBridgeStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	})
	return b
}

func TestBridgeStoreRestore(t *testing.T) {
	root := filepath.Join(t.TempDir(), "private")
	b := privateBridgeStore(t, root)
	if other, err := OpenBridgeStore(root); !errors.Is(err, ErrStoreBusy) {
		if other != nil {
			other.Close()
		}
		t.Fatal(err)
	}
	const name = "peers/2/queue/codex.json"
	want := filepath.Join(root, filepath.FromSlash(name))
	if got, err := b.LoadOr(name, "missing"); err != nil || got != "missing" {
		t.Fatal(got, err)
	}
	text := "中<&>\u2028\u2029" + "\\u2028"
	if got, err := b.Save(name, []string{text}); err != nil || got != want {
		t.Fatal(got, err)
	}
	if _, err := b.Save(name, make(chan int)); err == nil {
		t.Fatal("invalid state saved")
	}
	before, err := os.ReadFile(want)
	if err != nil || string(before) != "[\n \"中<&>\u2028\u2029\\\\u2028\"\n]" {
		t.Fatalf("%q %v", before, err)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{root, filepath.Dir(want), want} {
			info, e := os.Stat(p)
			perm := os.FileMode(0700)
			if p == want {
				perm = 0600
			}
			if e != nil || info.Mode().Perm() != perm {
				t.Fatal(p, info, e)
			}
		}
	}
	pending := filepath.Join(filepath.Dir(want), b.owner.tmp)
	if err := os.WriteFile(pending, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.LoadOr(name, nil); err == nil {
		t.Fatal("accepted pending file outside recovery")
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Touch("pause"); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
	if plain, err := OpenStore(root); err == nil {
		plain.Close()
		t.Fatal("wrong kind accepted")
	}
	b = privateBridgeStore(t, root)
	if _, err := os.Stat(pending); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unfinished write remained", err)
	}
	got, err := b.ReadBytes(name)
	if err != nil || !bytes.Equal(got, before) {
		t.Fatal("committed queue lost", err)
	}
	for _, broken := range [][]byte{nil, []byte("{"), {0xff}, []byte("null 1")} {
		if err := os.WriteFile(want, broken, 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := b.LoadOr(name, "fallback"); err != nil || got != "fallback" {
			t.Fatal(got, err)
		}
	}
	if _, err := b.Save(name, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := b.LoadOr(name, "fallback"); err != nil || got != nil {
		t.Fatal(got, err)
	}
}

func TestBridgeStorePauseAndPrivateFiles(t *testing.T) {
	root := t.TempDir()
	b := privateBridgeStore(t, root)
	pause := filepath.Join(root, "pause")
	if err := b.Touch("pause"); err != nil {
		t.Fatal(err)
	}
	if exists, err := b.Exists("pause"); err != nil || !exists {
		t.Fatal(exists, err)
	}
	if err := os.WriteFile(pause, []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	if err := os.Chtimes(pause, now, now); err != nil {
		t.Fatal(err)
	}
	if err := b.Touch("pause"); err != nil {
		t.Fatal(err)
	}
	data, err := b.ReadBytes("pause")
	info, e := os.Stat(pause)
	if e != nil || err != nil || string(data) != "kept" || !info.ModTime().Equal(now) {
		t.Fatal("touch changed file")
	}
	for range 2 {
		if err := b.Remove("pause"); err != nil {
			t.Fatal(err)
		}
	}
	if exists, err := b.Exists("pause"); err != nil || exists {
		t.Fatal(exists, err)
	}
	stamp := StoreStamp(time.Unix(0, 999999999).In(time.FixedZone("mock", -7*3600)))
	if stamp != "19691231-170000" {
		t.Fatal(stamp)
	}
	name := stamp + "-codex-abc123.txt"
	key := "outbox/" + name
	if leaf, err := b.WriteText(key, "原文\n"); err != nil || leaf != name {
		t.Fatal(leaf, err)
	}
	if _, err := b.WriteBytes(key, nil); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	if data, err := b.ReadBytes(key); err != nil || string(data) != "原文\n" {
		t.Fatal(data, err)
	}
	binary := "xfer/out/abcdef123456/示例.txt"
	if got, err := b.WriteBytes(binary, []byte{0, 1, 255}); err != nil || got != filepath.Join(root, filepath.FromSlash(binary)) {
		t.Fatal(got, err)
	}
	if _, err := b.Save(key, 123); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal(err)
	}
	if _, err := b.WriteText("held/file.txt", "\xff"); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal(err)
	}
}

func TestBridgeStoreUnsafe(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "bridge")
	b := privateBridgeStore(t, root)
	for _, key := range []string{"session.json", ".wxbridge-store", "queue/../sendq.json", "../config.json", "/pause", "peers//queue/test.json", "queue/CON.json", "queue\\codex.json", "xfer/out/../a.txt", "held/abc:1", "held/..", "shots/a."} {
		if _, err := b.Exists(key); !errors.Is(err, ErrStoreUnsafe) {
			t.Fatal(key, err)
		}
		if err := b.Remove(key); !errors.Is(err, ErrStoreUnsafe) {
			t.Fatal(key, err)
		}
	}
	if _, err := b.WriteText("held/Item.txt", "original"); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove("held/item.txt"); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal(err)
	}
	if _, err := b.Save("config.json", true); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "shared")
	if err := os.Link(filepath.Join(root, "config.json"), link); err != nil {
		t.Skip("hardlinks unavailable", err)
	}
	if _, err := b.LoadOr("config.json", false); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal("unsafe read accepted", err)
	}
	if err := b.Remove("config.json"); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal("unsafe remove accepted", err)
	}
	if data, err := os.ReadFile(link); err != nil || string(data) != "true" {
		t.Fatal(data, err)
	}
}

func TestBridgeStoreDirectoryLinks(t *testing.T) {
	root, target := t.TempDir(), t.TempDir()
	b := privateBridgeStore(t, root)
	if err := os.Symlink(target, filepath.Join(root, "queue")); err != nil {
		t.Skip("symlinks unavailable", err)
	}
	if _, err := b.Save("queue/codex.json", true); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal(err)
	}
	if _, err := b.LoadOr("queue/codex.json", 0); !errors.Is(err, ErrStoreUnsafe) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(target); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestBridgeStoreConcurrentQueue(t *testing.T) {
	b := privateBridgeStore(t, t.TempDir())
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			name := "queue/claude.json"
			if _, err := b.Save(name, []int{i, i}); err != nil {
				t.Error(err)
				return
			}
			raw, err := b.ReadBytes(name)
			var pair []int
			if err != nil || json.Unmarshal(raw, &pair) != nil || len(pair) != 2 || pair[0] != pair[1] {
				t.Error("torn queue", err)
			}
		})
	}
	wg.Wait()
	for _, name := range []string{"K", "k", "K"} {
		if strings.Map(storeFold, name) != "K" {
			t.Error(name)
		}
	}
}

func TestBridgeStoreStagedQueue(t *testing.T) {
	root := t.TempDir()
	store := privateBridgeStore(t, filepath.Join(root, "files"))
	input, _ := stageFixture(t)
	key := strings.TrimPrefix(testStageKey, ".wxbridge/")
	if _, err := store.WriteBytes(key, input[testStageKey]); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save("sendq.json", json.RawMessage(input[nativeSendQueue])); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteText("held/留存.txt", "本地"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = privateBridgeStore(t, filepath.Join(root, "files"))
	tree := BridgeTree{controlFile: input[controlFile]}
	for _, name := range []string{"sendq.json", key} {
		data, err := store.ReadBytes(name)
		if err != nil {
			t.Fatal(err)
		}
		tree[".wxbridge/"+name] = data
	}
	dst := filepath.Join(root, "transfer")
	if err := tree.WriteNew(dst); err != nil {
		t.Fatal(err)
	}
	restored, err := ReadBridgeTree(dst)
	if err != nil || len(restored) != 3 || ValidateNativeStages(restored, testStageUser) != nil {
		t.Fatal("staged queue did not transfer", err)
	}
	if ValidateNativeStages(restored, "other") == nil {
		t.Fatal("stage accepted for another owner")
	}
	f, err := ReadNativeStage(restored, testStageUser, testStagePath, "日报.txt", "file")
	if err != nil || !bytes.Equal(f.Data, input[testStageKey]) {
		t.Fatal("attachment changed", err)
	}
	delete(restored, testStageKey)
	if err := ValidateNativeStages(restored, testStageUser); err == nil {
		t.Fatal("missing attachment accepted")
	}
}

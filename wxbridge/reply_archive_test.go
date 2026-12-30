package wxbridge

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const replyTestName = "20261230-090807-codex-100000001.txt"

func TestReplyArchivePaths(t *testing.T) {
	for _, dir := range []string{".wxbridge/outbox/", ".wxbridge/peers/2/outbox/", ".wxbridge/peers/g19/outbox/"} {
		for _, name := range []string{
			replyTestName, "20261230-090807-0.txt", "20261230-090807-A_b.v-2-ABCD12.txt",
			"20261230-090807-" + strings.Repeat("a", 64) + "-" + strings.Repeat("1", 16) + ".txt",
		} {
			if !IsReplyArchive(dir + name) {
				t.Errorf("rejected %s%s", dir, name)
			}
		}
		for _, name := range []string{
			"", "other.txt", "20261230-09080-42.txt", "20261230-090807-.txt",
			"20261230-090807-" + strings.Repeat("a", 65) + "-12.txt",
			"20261230-090807-" + strings.Repeat("a", 17) + ".txt",
			"../" + replyTestName, "./" + replyTestName, "sub/" + replyTestName, replyTestName + "/",
			replyTestName + ".bak", replyTestName + ":other", replyTestName + "\n",
		} {
			if IsReplyArchive(dir + name) {
				t.Errorf("accepted %q", dir+name)
			}
		}
	}
	for _, dir := range []string{
		"", "outbox/", "/.wxbridge/outbox/", "./.wxbridge/outbox/", ".wxbridge//outbox/",
		".wxbridge/peers/2/../../outbox/", ".wxbridge/peers/0/outbox/", ".wxbridge/peers/01/outbox/",
		".wxbridge/peers/g0/outbox/", ".wxbridge/peers/g01/outbox/", ".wxbridge/peers/invalid/outbox/",
		".wxbridge/held/", ".wxbridge/unsent/", ".wxbridge/peers/g1/held/", ".wxbridge/peers/1/unsent/",
		"home/ws02/.wxbridge/outbox/", ".wxbridge\\outbox\\", ".wxbridge/queue/", ".wxbridge/Outbox/",
	} {
		if IsReplyArchive(dir + replyTestName) {
			t.Errorf("accepted directory %q", dir)
		}
	}
}

func TestReplyArchiveRestoreRetention(t *testing.T) {
	now := time.Unix(1800000000, 234567890).UTC()
	a := testArchives(t, func() time.Time { return now })
	cutoff := now.Add(-30 * 24 * time.Hour)
	const text = "答复正文🙂\n  第二行  \n"
	body := []byte(text)
	if err := a.RestoreReply("first", replyTestName, body, cutoff); err != nil {
		t.Fatal(err)
	}
	body[len(body)-1] = 'X'
	if err := a.RestoreReply("first", replyTestName, body, now); !errors.Is(err, os.ErrExist) {
		t.Fatal("overwrote an existing reply", err)
	}
	if err := a.RestoreReply("other", replyTestName, []byte("另一会话"), cutoff.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, key := range []archiveFolder{{"first", "held"}, {"first", "unsent"}, {"unknown", "outbox"}} {
		if data, err := a.Read(key.store, key.folder, replyTestName); !errors.Is(err, os.ErrNotExist) || data != nil {
			t.Fatal("archive escaped original folder", key, err)
		}
	}
	for range 2 {
		got, err := a.Read("first", "outbox", replyTestName)
		if err != nil || string(got) != text {
			t.Fatal("answer changed on read", err)
		}
		got[0] = 'Y'
	}
	rows := a.Entries()
	if len(rows) != 2 || rows[0] != (ArchiveItem{Store: "first", Folder: "outbox", Name: replyTestName, Kind: "file", Modified: cutoff}) {
		t.Fatalf("lost original timestamp or ownership: %+v", rows)
	}
	// A reply exactly 30 days old stays until the next tick beyond
	// that deadline. The adjacent scope has already expired.
	_, removed, err := a.Housekeep(nil, now, true, nil, nil)
	if err != nil || len(removed) != 1 || removed[0] != rows[1] {
		t.Fatal("wrong expired reply", removed, err)
	}
	now = now.Add(time.Second)
	_, removed, err = a.Housekeep(nil, now, true, nil, nil)
	if err != nil || len(removed) != 1 || removed[0] != rows[0] || len(a.Entries()) != 0 {
		t.Fatal("cold import extended reply lifetime", removed, err)
	}
}

func TestReplyArchiveRestoreRejectsInvalid(t *testing.T) {
	at := time.Unix(0, 0).UTC()
	a := testArchives(t, func() time.Time { return at.Add(time.Hour) })
	body := []byte("ok")
	for _, tc := range []struct {
		store, name string
		text        []byte
		when        time.Time
	}{
		{"", replyTestName, body, at}, {"../peer", replyTestName, body, at},
		{"first", "other.txt", body, at}, {"first", "../" + replyTestName, body, at},
		{"first", replyTestName, body, time.Time{}}, {"first", replyTestName, body, at.Add(-1)},
		{"first", replyTestName, nil, at}, {"first", replyTestName, []byte("a\x00b"), at},
		{"first", replyTestName, []byte{0xff}, at},
	} {
		if err := a.RestoreReply(tc.store, tc.name, tc.text, tc.when); !errors.Is(err, ErrStoreUnsafe) {
			t.Fatalf("invalid input %+v got %v", tc, err)
		}
	}
	large := bytes.Repeat([]byte("x"), (512<<10)+1)
	if err := a.RestoreReply("first", replyTestName, large, at); !errors.Is(err, ErrStoreLimit) || len(a.Entries()) != 0 {
		t.Fatal("oversize reply or partial write", err)
	}
	if err := a.RestoreReply("first", replyTestName, large[:512<<10], at); err != nil {
		t.Fatal("valid size boundary", err)
	}
	if rows := a.Entries(); len(rows) != 1 || !rows[0].Modified.Equal(at) {
		t.Fatal("lost Unix epoch", rows)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.RestoreReply("first", replyTestName, body, at); !errors.Is(err, os.ErrClosed) {
		t.Fatal("accepted closed store", err)
	}
}

func TestReplyArchiveTransferTrees(t *testing.T) {
	for _, layout := range []struct {
		name, marker, home string
		write              func(BridgeTree, string) error
		read               func(string) (BridgeTree, error)
	}{
		{"bridge", controlFile, "", BridgeTree.WriteNew, ReadBridgeTree},
		{"host", HostStateFile, "home/ws02/", BridgeTree.WriteHostNew, ReadHostTree},
	} {
		t.Run(layout.name, func(t *testing.T) {
			root := t.TempDir()
			dir := layout.home + ".wxbridge/"
			name := dir + "outbox/" + replyTestName
			tree := BridgeTree{
				layout.marker:                            []byte("{}"),
				name:                                     []byte("私聊答复\n"),
				dir + "peers/2/outbox/" + replyTestName:  []byte("另一个收件人"),
				dir + "peers/g1/outbox/" + replyTestName: []byte("群聊答复🙂"),
			}
			dst := filepath.Join(root, "accepted")
			if err := layout.write(tree, dst); err != nil {
				t.Fatal(err)
			}
			if err := layout.write(tree, dst); err == nil {
				t.Fatal("replaced an existing tree")
			}
			got, err := layout.read(dst)
			if err != nil || !reflect.DeepEqual(tree, got) {
				t.Fatal("reply tree changed", got, err)
			}
			for _, key := range []string{
				dir + "held/" + replyTestName, dir + "peers/2/unsent/" + replyTestName,
				dir + "peers/g01/outbox/" + replyTestName, dir + "outbox/cache.txt",
				dir + "outbox/../outbox/" + replyTestName, dir + "outbox/sub/" + replyTestName,
				dir + "outbox/" + strings.Replace(replyTestName, "codex", "Codex", 1),
			} {
				tree[key] = []byte("invalid")
				bad := filepath.Join(root, "rejected")
				if err := layout.write(tree, bad); err == nil {
					t.Errorf("accepted %q", key)
				}
				if _, err := os.Lstat(bad); !os.IsNotExist(err) {
					t.Fatal("invalid tree left a partial directory")
				}
				delete(tree, key)
			}
			tree[name] = make([]byte, (512<<10)+1)
			if err := layout.write(tree, filepath.Join(root, "large")); !errors.Is(err, ErrStoreLimit) {
				t.Fatal("accepted oversized reply", err)
			}

			// Also test the filesystem walk on a tree changed after export.
			outbox := filepath.Dir(filepath.Join(dst, filepath.FromSlash(name)))
			bad := filepath.Join(outbox, "unlisted.txt")
			if err := os.WriteFile(bad, []byte("invalid"), 0600); err != nil {
				t.Fatal(err)
			}
			if rows, err := layout.read(dst); err == nil || rows != nil {
				t.Fatal("unlisted file admitted")
			}
			if err := os.Remove(bad); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(outbox, "nested"), 0700); err != nil {
				t.Fatal(err)
			}
			if rows, err := layout.read(dst); err == nil || rows != nil {
				t.Fatal("nested reply folder admitted")
			}
		})
	}
}

func TestReplyArchiveLinkedFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		link func(string, string) error
	}{{"hardlink", os.Link}, {"symlink", os.Symlink}} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "transfer")
			tree := BridgeTree{controlFile: []byte("{}"), ".wxbridge/outbox/" + replyTestName: []byte("original")}
			if err := tree.WriteNew(dir); err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(parent, "outside.txt")
			if err := os.WriteFile(source, []byte("unrelated"), 0600); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, ".wxbridge", "outbox", "20261230-090808-a1.txt")
			if err := tc.link(source, target); err != nil {
				t.Skipf("fixture link unavailable: %v", err)
			}
			if rows, err := ReadBridgeTree(dir); err == nil || rows != nil {
				t.Fatal("accepted linked archive")
			}
			if data, err := os.ReadFile(source); err != nil || string(data) != "unrelated" {
				t.Fatal("linked file changed", err)
			}
		})
	}
}

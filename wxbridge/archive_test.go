package wxbridge

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func testArchives(t *testing.T, now func() time.Time) *ArchiveStore {
	t.Helper()
	a, err := NewArchiveStore(now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

func TestArchiveReplay(t *testing.T) {
	var previous []ArchiveItem
	now := time.Unix(1700000000, 123)
	var oldRoot string
	for i := range 2 {
		a := testArchives(t, func() time.Time { return now })
		root := a.root.Name()
		if root == oldRoot {
			t.Fatal("reused root")
		}
		oldRoot = root
		payload := []byte{0, 1, 10, 255, 0}
		for _, store := range []string{"second", "main"} {
			if err := a.WriteText(store, "unsent", "固定编号.txt", "整段\n消息"); err != nil {
				t.Fatal(err)
			}
			if err := a.WriteText(store, "outbox", "固定编号.txt", "长答复"); err != nil {
				t.Fatal(err)
			}
			if err := a.WriteBytes(store, "held", "固定编号.txt", payload); err != nil {
				t.Fatal(err)
			}
			if err := a.WriteText(store, "held", "固定编号.txt", "不可覆盖"); err != os.ErrExist {
				t.Fatal(err)
			}
		}
		payload[0] = 42
		got, err := a.Read("main", "held", "固定编号.txt")
		if err != nil || !bytes.Equal(got, []byte{0, 1, 10, 255, 0}) {
			t.Fatal(got, err)
		}
		got[1] = 91
		d := a.folders[archiveFolder{"main", "held"}]
		rec := d.files["固定编号.txt"]
		body, err := os.ReadFile(filepath.Join(d.root.Name(), rec.leaf))
		if err != nil || !bytes.Equal(body, []byte{0, 1, 10, 255, 0}) {
			t.Fatal("disk payload", err)
		}
		rows := a.Entries()
		if len(rows) != 6 || rows[0].Store != "main" || rows[0].Folder != "held" || rows[5].Store != "second" || rows[5].Folder != "unsent" || rows[2].Modified != now {
			t.Fatal(rows)
		}
		if i == 1 && !slices.Equal(previous, rows) {
			t.Fatal("replay changed", rows)
		}
		previous = rows
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(root); !os.IsNotExist(err) {
			t.Fatal("root retained", err)
		}
		if _, err := a.Read("second", "outbox", "固定编号.txt"); err != os.ErrClosed {
			t.Fatal("closed", err)
		}
	}
}

package wxbridge

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHeartbeatTreeWriter(t *testing.T) {
	root := filepath.Join(t.TempDir(), "home")
	tree, err := OpenHeartbeatTree(root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if other, e := OpenHeartbeatTree(root, true); e == nil {
		other.Close()
		t.Fatal("opened existing tree for writes")
	}
	doc := []byte(`{"state":"running"}`)
	for _, user := range []string{"", "../ws02", "x/other", "con", "com1", "ws02:stream", "a.b"} {
		if e := tree.Publish(user, doc); e == nil {
			t.Fatal(user)
		}
	}
	for _, bad := range [][]byte{nil, []byte("{"), make([]byte, 4097)} {
		if e := tree.Publish("ws02", bad); e == nil {
			t.Fatal("bad file accepted")
		}
	}
	if err := tree.Publish("ws02", doc); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenHeartbeatTree(root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if !reader.Current() || reader.Publish("ws02", doc) == nil {
		t.Fatal("read only")
	}
	path := filepath.Join(root, "ws02", ".wxbridge", "status.json")
	if e := os.Link(path, filepath.Join(root, "other")); e != nil {
		t.Fatal(e)
	}
	if tree.Publish("ws02", []byte("{}")) == nil {
		t.Fatal("replaced shared status")
	}
	b, e := os.ReadFile(path)
	if e != nil || string(b) != string(doc) {
		t.Fatal(e)
	}
}

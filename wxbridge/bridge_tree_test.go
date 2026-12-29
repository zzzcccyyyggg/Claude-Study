package wxbridge

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestBridgeTreeExclusiveLayout(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "新样本")
	tree := BridgeTree{
		controlFile:                            []byte("{}"),
		".wxbridge/pause":                      {},
		".wxbridge/route.json":                 []byte("{}"),
		".wxbridge/peers/2/bubbles.json":       []byte("[]"),
		".wxbridge/peers/g10/queue/codex.json": []byte("[]"),
		"data/transfer/in/说明.txt":              []byte("合成样本"),
	}
	if _, e := ReadBridgeTree(root); e == nil {
		t.Fatal("initialized an input folder")
	}
	if e := tree.WriteNew(root); e != nil {
		t.Fatal(e)
	}
	if e := tree.WriteNew(root); e == nil {
		t.Fatal("target overwritten")
	}
	if _, e := OpenTransferStore(root, false); e == nil {
		t.Fatal("opened as session")
	}
	if got, e := ReadBridgeTree(root); e != nil || !reflect.DeepEqual(got, tree) {
		t.Fatal(got, e)
	}
	if _, e := os.Stat(filepath.Join(root, storeMarker)); !os.IsNotExist(e) {
		t.Fatal("unexpected marker")
	}
	for _, k := range []string{"../route.json", ".wxbridge/peers/../bubbles.json", ".wxbridge/peers/02/route.json", ".wxbridge/log", "data/transfer/in/../x", "data/transfer/in/a.txt:other", "data/transfer/in/nul.txt", "data/transfer/in/x.", "fake/peers/g2/pending.json", "queue/claude.json"} {
		bad := BridgeTree{controlFile: []byte("{}"), k: []byte("bad")}
		if e := bad.WriteNew(filepath.Join(dir, "invalid")); !errors.Is(e, ErrStoreUnsafe) {
			t.Fatalf("%s: %v", k, e)
		}
	}
	if _, e := os.Stat(filepath.Join(dir, "invalid")); !os.IsNotExist(e) {
		t.Fatal("invalid tree created a folder")
	}
}

func TestBridgeTreeRefusesSharedFiles(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "copy")
	tree := BridgeTree{controlFile: []byte("{}")}
	if e := tree.WriteNew(root); e != nil {
		t.Fatal(e)
	}
	source := filepath.Join(root, filepath.FromSlash(controlFile))
	if e := os.Link(source, filepath.Join(dir, "also")); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadBridgeTree(root); e == nil {
		t.Fatal("read a hardlink")
	}
}

func TestBridgeTreeDirectoryLinks(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "copy")
	authorized := filepath.Join(dir, "authorized")
	if e := (BridgeTree{controlFile: []byte("{}")}).WriteNew(authorized); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(authorized, root); e != nil {
		t.Skip("symlink creation unavailable")
	}
	if _, e := ReadBridgeTree(root); e == nil {
		t.Fatal("followed input link")
	}
	if e := (BridgeTree{controlFile: []byte("{}")}).WriteNew(filepath.Join(root, "extra")); e == nil {
		t.Fatal("wrote through parent link")
	}
}

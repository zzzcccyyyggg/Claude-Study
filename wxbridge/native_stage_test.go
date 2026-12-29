package wxbridge

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const testStageUser = "chatalpha"
const testStageSlot = "af0123456789"
const testStageKey = nativeStagePrefix + testStageSlot + "/日报.txt"
const testStagePath = "/home/" + testStageUser + "/" + testStageKey

func stageFixture(t *testing.T) (BridgeTree, map[string]string) {
	t.Helper()
	files := BridgeTree{controlFile: []byte("{}")}
	f := Attachment{Name: "日报.txt", Data: []byte("ok")}
	p, err := PutNativeStage(files, testStageUser, testStageSlot, "file", f)
	if err != nil || p != testStagePath {
		t.Fatal(p, err)
	}
	f.Data[0] = 'x'
	row := map[string]string{"kind": "file", "id": "ab1234dc5678", "to": "乙", "media": "file", "text": f.Name, "path": p}
	files[nativeSendQueue], _ = json.Marshal([]any{map[string]any{"id": "a", "text": "已收到", "times": map[string]int{"seen": 2}}, row})
	return files, row
}

func TestNativeStageRoundtrip(t *testing.T) {
	tree, item := stageFixture(t)
	if e := ValidateNativeStages(tree, testStageUser); e != nil {
		t.Fatal(e)
	}
	if _, e := PutNativeStage(tree, testStageUser, testStageSlot, "file", Attachment{Name: "second.txt", Data: []byte("two")}); e == nil {
		t.Fatal("directory reused")
	}
	got, err := ReadNativeStage(tree, "", testStagePath, "日报.txt", "file")
	if err != nil || string(got.Data) != "ok" {
		t.Fatal(got, err)
	}
	got.Data[0] = 'x'
	if string(tree[testStageKey]) != "ok" {
		t.Fatal("aliased stage")
	}
	delete(item, "to")
	tree[nativeSendQueue], _ = json.Marshal([]any{item})
	if e := ValidateNativeStages(tree, ""); e != nil {
		t.Fatal(e)
	}
	for _, k := range []string{"sent.json", "got.json", "files.json", "peers/3/got.json", "peers/g3/files.json"} {
		tree[".wxbridge/"+k] = []byte("[]")
	}
	tree["data/transfer/out/日报.txt"] = bytes.Repeat([]byte("a"), (512<<10)+1)
	root := t.TempDir()
	dst := filepath.Join(root, "bridge")
	if err := tree.WriteNew(dst); err != nil {
		t.Fatal(err)
	}
	if got, e := ReadBridgeTree(dst); e != nil || !reflect.DeepEqual(tree, got) {
		t.Fatal(e)
	}
	host := BridgeTree{HostStateFile: []byte("{}")}
	for key, data := range tree {
		if key == controlFile {
			continue
		}
		user := testStageUser
		if strings.HasPrefix(key, "data/") {
			user = "workalpha"
		}
		host["home/"+user+"/"+key] = data
	}
	dst = filepath.Join(root, "host")
	if err := host.WriteHostNew(dst); err != nil {
		t.Fatal(err)
	}
	if got, e := ReadHostTree(dst); e != nil || !reflect.DeepEqual(host, got) {
		t.Fatal(e)
	}
	misbound := BridgeTree{HostStateFile: []byte("{}"), "home/chatbeta/" + testStageKey: tree[testStageKey], "home/chatbeta/" + nativeSendQueue: tree[nativeSendQueue]}
	if ValidateHostTree(misbound) == nil {
		t.Fatal("stage belongs to another communication area")
	}
	if err := os.Link(filepath.Join(dst, "home", testStageUser, filepath.FromSlash(testStageKey)), filepath.Join(root, "other")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadHostTree(dst); err == nil {
		t.Fatal("accepted hardlink")
	}
}

func TestNativeStageRejectsInvalidMappings(t *testing.T) {
	tree, row := stageFixture(t)
	reject := func(label string, q BridgeTree) {
		t.Helper()
		if ValidateNativeStages(q, testStageUser) == nil || bridgeLayout.validate(q) == nil {
			t.Fatal(label)
		}
	}
	bad := maps.Clone(tree)
	delete(bad, testStageKey)
	reject("missing", bad)
	bad = maps.Clone(tree)
	delete(bad, nativeSendQueue)
	reject("orphan", bad)
	bad = maps.Clone(tree)
	bad[nativeStagePrefix+testStageSlot+"/other.txt"] = []byte("ok")
	reject("extra sibling", bad)
	bad = maps.Clone(tree)
	old := maps.Clone(row)
	old["id"] = "different"
	bad[nativeSendQueue], _ = json.Marshal([]any{row, old})
	reject("stage consumed twice", bad)
	second, err := PutNativeStage(bad, "chatbeta", "123123123123", "file", Attachment{Name: "日报.txt", Data: []byte("ok")})
	if err != nil {
		t.Fatal(err)
	}
	old["path"] = second
	bad[nativeSendQueue], _ = json.Marshal([]any{row, old})
	reject("mixed homes", bad)
	for key, changes := range map[string][]string{
		"path": {"", testStageKey, "/home/../" + testStageKey, "/home/" + testStageUser + "//" + testStageKey,
			strings.Replace(testStagePath, testStageSlot, "ABCDEF123456", 1), testStagePath + "/../日报.txt",
			"C:\\" + testStageKey, "\\\\server\\share\\file.txt", "/tmp/" + testStageKey, testStagePath + "\x00"},
		"text": {"wrong.txt", "../日报.txt", "日报.TXT"},
		"kind": {"notice", "wrong"}, "id": {"", "bad!"}, "to": {""}, "media": {"image", "other"}, "target": {"codex"},
	} {
		for _, change := range changes {
			item := maps.Clone(row)
			item[key] = change
			bad = maps.Clone(tree)
			bad[nativeSendQueue], _ = json.Marshal([]any{item})
			reject(key, bad)
		}
	}
	bad = maps.Clone(tree)
	bad[nativeSendQueue] = bytes.Replace(tree[nativeSendQueue], []byte(`"media":"file"`), []byte(`"media":"image","media":"file"`), 1)
	reject("duplicate JSON keys", bad)
	for _, data := range [][]byte{nil, []byte("password=synthetic"), []byte("%PDF-1.5"), {0xff, 0xff}} {
		bad = maps.Clone(tree)
		bad[testStageKey] = data
		reject("unacceptable contents", bad)
	}
	if _, e := ReadNativeStage(tree, "another", testStagePath, row["text"], "file"); e == nil {
		t.Fatal("wrong home")
	}
}

func TestNativeStageNamesMediaAndCapacity(t *testing.T) {
	cases := []struct{ name, kind, data string }{
		{"a.png", "image", "\x89PNG\r\n\x1a\n"},
		{"b.gif", "file", "GIF89a"},
		{"c.txt", "file", "合法合成文本"},
	}
	for _, c := range cases {
		file := Attachment{Name: c.name, Data: []byte(c.data)}
		if !ValidateNativeMedia(file, c.kind) || ValidateNativeMedia(file, map[string]string{"file": "image", "image": "file"}[c.kind]) {
			t.Fatal(c.name)
		}
	}
	f := Attachment{Name: "demo.txt", Data: []byte("ok")}
	for _, name := range []string{"abc.", "prn.txt", "lpt¹.txt", "con .txt", "nul.txt", "id_abc.txt", "hidden.key", ".secret", "a:b.txt", "x|x.txt", "f\\f.txt", "x?.txt", "/path.txt"} {
		copy := f
		copy.Name = name
		if _, e := PutNativeStage(BridgeTree{}, testStageUser, testStageSlot, "file", copy); e == nil {
			t.Fatal(name)
		}
	}
	for _, folder := range []string{"", ".", "../", "af012345678", "AF0123456789", "af012345678g", "af01234567899"} {
		if _, e := PutNativeStage(BridgeTree{}, testStageUser, folder, "file", f); e == nil {
			t.Fatal(folder)
		}
	}
	tree := BridgeTree{controlFile: make([]byte, bridgeTreeLimit-1)}
	if _, e := PutNativeStage(tree, testStageUser, testStageSlot, "file", f); e == nil || len(tree) != 1 {
		t.Fatal("non-atomic limit")
	}
	if _, e := PutNativeStage(BridgeTree{}, "", testStageSlot, "file", f); e == nil {
		t.Fatal("missing user")
	}
}

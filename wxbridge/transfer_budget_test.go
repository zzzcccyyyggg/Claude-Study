package wxbridge

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"testing"
)

func TestLargeOutputUsage(t *testing.T) {
	const n = smallTransfer + 1
	for _, home := range []string{"", "home/workalpha/"} {
		out := home + "data/transfer/out/数据.csv"
		stage := home + testStageKey
		if a, b := LargeOutputUsage(out, n); a != n || b != 0 {
			t.Fatal("workspace", a, b)
		}
		if a, b := LargeOutputUsage(stage, n); a != 0 || b != n {
			t.Fatal("queue", a, b)
		}
		for _, key := range []string{out, stage} {
			for _, size := range []int{-1, 0, smallTransfer} {
				if a, b := LargeOutputUsage(key, size); a != 0 || b != 0 {
					t.Fatal("charged small file")
				}
			}
		}
		for _, rel := range []string{"data/transfer/in/a.txt", "data/transfer/out/", "data/transfer/out/.hidden", "data//transfer/out/a.csv",
			"data/transfer/out/a/b.csv", "data/transfer/out/../a.csv", "data/transfer/out/a\\b.csv", "data/transfer/out/NUL.csv", "data/transfer/out/x:bad",
			"data/transfer/out/报告token.csv", ".wxbridge/xfer/out/abcdef/日报.txt", ".wxbridge/xfer/out/ABCDEF123456/日报.txt",
			nativeStagePrefix + testStageSlot + "/d/b.txt", nativeStagePrefix + testStageSlot + "/.hidden",
			"control/contacts.json", "snapshot.json", HostHistoryFile, "/data/transfer/out/a.csv"} {
			if a, b := LargeOutputUsage(home+rel, n); a != 0 || b != 0 {
				t.Fatal(home + rel)
			}
		}
	}
	for _, home := range []string{"home/", "home/../", "/home/alfa/", "home/Alpha/", "home/a/", "home/alfa/home/bravo/"} {
		if a, b := LargeOutputUsage(home+testStageKey, n); a != 0 || b != 0 {
			t.Fatal(home)
		}
	}
}

func TestLargeOutputBudget(t *testing.T) {
	// Probe the full boundaries without making a 64 MiB history fixture.
	b := hostLayout.budget()
	const out = "home/workalpha/data/transfer/out/a.pdf"
	const staged = "home/chatalpha/" + testStageKey
	if !b.add(out, 25<<20) || !b.add(staged, 20<<20) || b.add("home/workbeta/data/transfer/out/b.pdf", smallTransfer+1) {
		t.Fatal("host output total")
	}
	b = hostLayout.budget()
	if !b.add(staged, 20<<20) || b.add("home/chatbeta/"+testStageKey, smallTransfer+1) {
		t.Fatal("host stage total")
	}
	for _, historyFirst := range []bool{false, true} {
		b = hostLayout.budget()
		const history = (4 << 20) + 32 + (60 << 20) + 1024
		if historyFirst && !b.add(HostHistoryFile, history) {
			t.Fatal("history first")
		}
		if !b.add(out, 25<<20) || !b.add(staged, 20<<20) || !b.add("home/workalpha/data/transfer/in/input.bin", 3<<20) ||
			!b.add(HostStateFile, 512<<10) || !b.add("study/host.json", (512<<10)-32) {
			t.Fatal("independent allowances")
		}
		if !historyFirst && (b.readLimit(HostHistoryFile) != history || !b.add(HostHistoryFile, history)) {
			t.Fatal("history last")
		}
		if b.normal != 0 || b.add("home/chatalpha/.wxbridge/config.json", 1) {
			t.Fatal("ordinary capacity grew")
		}
	}
	for _, tc := range []struct {
		key string
		n   int
	}{
		{HostHistoryFile, hostSessionBase + hostSessionExtra + 1}, {HostIndexFile, (512 << 10) + 1},
		{"home/workalpha/data/transfer/in/a.bin", (3 << 20) + 1}, {out, (25 << 20) + 1}, {staged, (20 << 20) + 1},
	} {
		b = hostLayout.budget()
		if b.readLimit(tc.key) >= tc.n || b.add(tc.key, tc.n) {
			t.Fatal(tc)
		}
	}
	b = bridgeLayout.budget()
	if !b.add(controlFile, 2) || !b.add("data/transfer/in/input.bin", bridgeTreeLimit-2) ||
		!b.add("data/transfer/out/new.pdf", smallTransfer+1) || b.add("data/transfer/out/small.csv", 1) {
		t.Fatal("charged small file to large budget")
	}
	b = bridgeLayout.budget()
	if !b.add("data/transfer/out/new.pdf", 25<<20) || !b.add("data/transfer/out/small.csv", smallTransfer) {
		t.Fatal("small allowance lost")
	}
}

func TestLargeOutputTreeRoundTrip(t *testing.T) {
	const stage = nativeStagePrefix + testStageSlot + "/资料.pdf"
	const out = "data/transfer/out/资料.pdf"
	tree := BridgeTree{controlFile: []byte("{}")}
	body := make([]byte, (4<<20)+1)
	copy(body, "%PDF-")
	tree[out] = body
	logical, err := PutNativeStage(tree, testStageUser, testStageSlot, "file", Attachment{Name: "资料.pdf", Data: body})
	if err != nil {
		t.Fatal(err)
	}
	tree[nativeSendQueue], _ = json.Marshal([]map[string]string{{"kind": "file", "id": "a", "path": logical, "to": "甲", "text": "资料.pdf", "media": "file"}})
	root := t.TempDir()
	dest := filepath.Join(root, "bridge")
	if err := tree.WriteNew(dest); err != nil {
		t.Fatal(err)
	}
	got, err := ReadBridgeTree(dest)
	if err != nil || !maps.EqualFunc(got, tree, bytes.Equal) {
		t.Fatal("bridge roundtrip", err)
	}
	host := BridgeTree{HostStateFile: []byte("{}"), "home/workalpha/" + out: body, "home/" + testStageUser + "/" + stage: tree[stage], "home/" + testStageUser + "/" + nativeSendQueue: tree[nativeSendQueue]}
	dest = filepath.Join(root, "host")
	if err := host.WriteHostNew(dest); err != nil {
		t.Fatal(err)
	}
	got, err = ReadHostTree(dest)
	if err != nil || !maps.EqualFunc(got, host, bytes.Equal) {
		t.Fatal("host roundtrip", err)
	}
	delete(host, "home/"+testStageUser+"/"+nativeSendQueue)
	if ValidateHostTree(host) == nil {
		t.Fatal("unbound stage")
	}
}

func TestLargeOutputStageTotal(t *testing.T) {
	data := make([]byte, NativeStageLimit+1)
	copy(data, "%PDF-")
	tree := BridgeTree{controlFile: []byte("{}")}
	put := func(folder string, raw []byte) error {
		_, err := PutNativeStage(tree, testStageUser, folder, "file", Attachment{Name: "资料.pdf", Data: raw})
		return err
	}
	if put(testStageSlot, data) == nil || put(testStageSlot, data[:NativeStageLimit-5]) != nil || put("a12345678901", data[:5]) != nil {
		t.Fatal("exact combined limit")
	}
	if put("b12345678901", data[:5]) == nil || len(tree) != 3 {
		t.Fatal("small file bypassed queue limit")
	}
}

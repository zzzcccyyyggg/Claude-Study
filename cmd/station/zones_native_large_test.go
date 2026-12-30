package main

import (
	"bytes"
	"fmt"
	"path"
	"testing"
	"wscompute/wxbridge"
	"wscompute/xfer"
)

// Import directly from an indexed workspace, independent of event-line limits.
func largeDirectory(f *collectionFlow, files ...[]byte) error {
	f.t.Helper()
	tree := wxbridge.BridgeTree{}
	index := newNativeIndex(f.z.now)
	for i, data := range files {
		name := fmt.Sprintf("报告%d.pdf", i)
		tree[nativeOutputRoot+name] = data
		index.Outputs = append(index.Outputs, nativeOutput{Name: name, Owners: []string{"主控"}, ModifiedNS: f.z.now.UnixNano(), SHA256: digestFile(data), State: "pending"})
	}
	return f.z.loadOutputDirectory(tree, index, nil, nil, true)
}

func TestNativeLargeOutputQueue(t *testing.T) {
	f := collectionStart(t, false)
	const name = "报告0.pdf"
	data := make([]byte, (512<<10)+1)
	copy(data, "%PDF-1.4\n%\xff")
	if err := largeDirectory(f, data); err != nil {
		t.Fatal(err)
	}
	scanOutputs(f, 2)
	outputState(f, name, "queued")
	tree, err := f.z.nativeSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := nativeList[nativeReply](tree[nativeRoot+"sendq.json"], 256)
	if err != nil || len(rows) != 1 || rows[0].To != "主控" || rows[0].Kind != "file" {
		t.Fatal("missing queued file", err)
	}
	stage := nativeStageRoot + path.Base(path.Dir(rows[0].Path)) + "/" + name
	if !bytes.Equal(data, tree[stage]) || !bytes.Equal(data, tree[nativeOutputRoot+name]) {
		t.Fatal("migration bytes")
	}
	for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false)} {
		g.restart()
		next := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if next["to"] != "主控" || !bytes.Equal(next["attachment"].(*labFile).Data, data) {
			t.Fatal("misdirected or incomplete data")
		}
		g.send(zoneInput{Op: "ack", ID: next["id"].(string)}, "ack")
		outputState(g, name, "sent")
		g.restart()
		scanOutputs(g, 2)
		g.reject(zoneInput{Op: "dispatch-peek"})
		again := g.send(dispatchMsg("take", "/取 "+name), "reply")
		if !bytes.Equal(again["attachment"].(*labFile).Data, data) {
			t.Fatal("publication lost")
		}
		confirm := zoneInput{Op: "verify-delivery", ID: again["receipt"].(string), Delivery: []wxbridge.ChatEvidence{{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}}}}}
		g.send(confirm, "ack")
		g.reject(confirm)
	}
}

func TestNativeLargeOutputCapacity(t *testing.T) {
	data := make([]byte, xfer.MaxFileSize)
	copy(data, "%PDF-1.4\n%\xff")
	f := collectionStart(t, false)
	if err := largeDirectory(f, data); err != nil {
		t.Fatal(err)
	}
	tree, err := f.z.nativeSnapshot()
	if err != nil || !bytes.Equal(tree[nativeOutputRoot+"报告0.pdf"], data) {
		t.Fatal("exact transfer limit", err)
	}
	target := collectionStart(t, false)
	if err := target.z.loadBridgeSeed(&bridgeSeed{Files: tree, ImportID: freshImportID()}); err != nil {
		t.Fatal(err)
	}
	item := target.z.outputs.entries["报告0.pdf"]
	if item == nil || item.item.Size != int64(len(data)) || item.digest != digestFile(data) {
		t.Fatal("restored transfer")
	}
	if largeDirectory(collectionStart(t, false), data, data[:1]) == nil {
		t.Fatal("small file overflowed directory")
	}
	small := make([][]byte, 65)
	for i := range small {
		small[i] = data[:12]
	}
	if largeDirectory(collectionStart(t, false), small[:64]...) != nil || largeDirectory(collectionStart(t, false), small...) == nil {
		t.Fatal("64 file boundary")
	}
}

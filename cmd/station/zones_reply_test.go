package main

import (
	"encoding/hex"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func longReplyFlow(t *testing.T, group bool, text string) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	q := collectionMsg("long")
	if group {
		q.Message.Title, q.Message.Sender, q.Message.Text = "项目组(3)", "张三", "@助手 进度"
	}
	id := f.send(q, "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: text}, "completed")
	return f
}

func TestZoneReplyArchiveRoundTrip(t *testing.T) {
	for _, group := range []bool{true, false} {
		raw := "首行\nGenerated Image:\u3000└ synthetic Saved to: file:///demo/card.png\n" + strings.Repeat("好🌸", 2520)
		f := longReplyFlow(t, group, raw)
		entries := listArchive(f, "outbox")
		if len(entries) != 1 {
			t.Fatal(entries)
		}
		name := entries[0]["name"].(string)
		key := nativeRoot + "outbox/" + name
		if group {
			key = nativeRoot + "peers/g1/outbox/" + name
		}
		tree, err := f.z.nativeSnapshot()
		if err != nil || string(tree[key]) != raw {
			t.Fatal("missing file", err)
		}
		plain := maps.Clone(tree)
		delete(plain, "snapshot.json")
		rows, e := nativeList[nativeReply](plain[nativeRoot+"sendq.json"], 256)
		if e != nil || len(rows) != 3 || strings.Contains(rows[0].Text, "Generated Image:") {
			t.Fatal("invalid display")
		}
		for i := range rows {
			rows[i].Kind = ""
		}
		plain[nativeRoot+"sendq.json"] = nativeJSON(rows)
		for i, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false), nativeStoreFlow(t, nativeFresh(t, plain))} {
			g.restart()
			if got := listArchive(g, "outbox"); len(got) != 1 || i < 2 && !reflect.DeepEqual(got, entries) {
				t.Fatal("archive identity", i, got)
			}
			for _, want := range rows {
				r := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
				if r["parts"].([]string)[0] != want.Text {
					t.Fatal("renumbered")
				}
				g.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
			}
			g.restart()
			restore, err := g.z.nativeSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			h := nativeStoreFlow(t, nativeFresh(t, restore))
			h.reject(zoneInput{Op: "dispatch-peek"})
			if h.send(zoneInput{Op: "archive-read", ID: name}, "archive-read")["text"] != raw {
				t.Fatal("delivered archive changed")
			}
		}
	}
}

func TestZoneReplyArchiveInvalid(t *testing.T) {
	f := longReplyFlow(t, true, strings.Repeat("答复", 2600))
	tree, e := f.z.nativeSnapshot()
	if e != nil {
		t.Fatal(e)
	}
	const q = nativeRoot + "sendq.json"
	for _, bad := range []string{"slot", "owner", "digest", "serial", "lost", "duplicate", "orphan", "prefix", "unbound", "path", "other", "changed", "cut", "repeat", "reversed", "delay", "kind", "future", "wrong-slot"} {
		t.Run(bad, func(t *testing.T) {
			files := maps.Clone(tree)
			meta, e := readNativeIndex(files)
			if e != nil {
				t.Fatal(e)
			}
			rows, e := nativeList[nativeReply](files[q], 256)
			if e != nil || len(rows) != 3 || len(meta.Archives) != 1 || len(meta.Groups) != 3 {
				t.Fatal("fixture")
			}
			delete(files, "snapshot.json")
			a := &meta.Archives[0]
			key := nativeRoot + "peers/g1/outbox/" + a.Name
			plain := false
			switch bad {
			case "slot":
				a.Slot = "g2"
			case "owner":
				a.Member = "其他成员"
			case "digest":
				a.SHA256 = ""
			case "serial":
				meta.ArchiveSerial = 0
			case "lost":
				delete(files, key)
				delete(meta.Hashes, key)
			case "duplicate":
				meta.Archives = append(meta.Archives, *a)
				meta.ArchiveSerial++
			case "orphan":
				meta.Archives = nil
				meta.ArchiveSerial = 0
			case "prefix":
				rows[0].Text = "错误成员（1/3）：首段"
			case "unbound":
				rows = nil
				plain = true
			case "path":
				a.Name = "../" + a.Name
			case "other":
				files[nativeRoot+"outbox/"+a.Name] = files[key]
			case "changed":
				files[key] = []byte("短文")
				a.SHA256 = digestFile(files[key])
			case "cut":
				rows = rows[:2]
				plain = true
			case "repeat":
				dup := rows[2]
				dup.ID = "extra"
				rows = append(rows, dup)
				plain = true
			case "reversed":
				rows[0], rows[1] = rows[1], rows[0]
				plain = true
			case "delay":
				rows[1].Times = rows[0].Times
				plain = true
			case "kind":
				rows[2].Kind = "ack"
				plain = true
			case "future":
				a.Modified = f.z.now.Add(time.Minute)
			case "wrong-slot":
				meta.Groups[2].Slot = "g2"
			}
			files[q] = nativeJSON(rows)
			if !plain {
				meta.seal(files)
			}
			z, e := newZones()
			if e != nil {
				t.Fatal(e)
			}
			defer z.close()
			z.now = f.z.now
			if z.loadBridgeSeed(&bridgeSeed{Files: files}) == nil {
				t.Fatal("invalid reply recovered")
			}
		})
	}
}

func TestZoneReplyOrdinaryNotice(t *testing.T) {
	for _, name := range []string{"例子.txt", "20240101-000000-codex-000001.txt"} {
		text := "示例。答复全文 5000 字，太长，上面是开头部分；全文存在通讯区里（outbox/" + name + "）"
		f := longReplyFlow(t, false, text)
		g := hostCycle(t, f, false)
		r := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
		if r["parts"].([]string)[0] != "[codex] "+text || len(listArchive(g, "outbox")) != 0 {
			t.Fatal("ordinary text became an archive")
		}
	}
}

func TestZoneReplyPolledDuplicate(t *testing.T) {
	f := collectionStart(t, false)
	const name = "季度.txt"
	file := wxbridge.Attachment{Name: name, Data: []byte("same")}
	first := f.z.outbound.Check(f.z.now, "主控", "auto", file)
	if _, ok := f.z.outbound.Take(f.z.now, "主控", first.ID); !ok {
		t.Fatal("missing first file")
	}
	f.send(directoryPut(name, "same"), "workspace-output")
	scanOutputs(f, 2)
	peek := zoneInput{Op: "dispatch-peek"}
	r := f.send(peek, "notice")
	if a := r["attachment"].(*labFile); a.Name != name || string(a.Data) != "same" {
		t.Fatal("unexpected file")
	}
	f.send(zoneInput{Op: "ack", ID: r["id"].(string)}, "ack")
	f.send(directoryPut(name, "same"), "workspace-output")
	scanOutputs(f, 2)
	f.reject(peek)
	outputState(f, name, "duplicate")
}

// Hashes from the v11 executable at 9e307e9, before direct reply cleaning.
func TestZoneReplyRevision11(t *testing.T) {
	answer := "第一行\nGenerated Image:\u3000└ synthetic Saved to: file:///demo/card.png\n第二行"
	inputs := []zoneInput{assistMessage("old", "核对旧答复"), {Op: "act", ID: "req-000000000002", Answer: answer}, {Op: "dispatch-peek"}}
	hashes := []string{
		"998fffaab4c8e0b2422b7a4af75f4cc2dd8bbf499bde50d6ac4c3b332755dd38",
		"0bb20721b0ed39052bf7dd351b07f45f25905b94955982555e1d57d1b20eb531",
		"05d19bc3a4f852a9bb0fae364c22679305f70630df36df8d3f1d88c2d8d989a4"}
	h := &zoneHistory{Version: 1, Epoch: time.Unix(1700000000, 0).UTC()}
	for i, q := range inputs {
		raw, e := hex.DecodeString(hashes[i])
		if e != nil || len(raw) != 32 {
			t.Fatal(e)
		}
		h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: 11, Request: q, Result: [32]byte(raw)})
	}
	f, e := replayConnectionHistory(t, h)
	if e != nil {
		t.Fatal(e)
	}
	if f.send(inputs[2], "outbox")["parts"].([]string)[0] != "[claude] "+answer {
		t.Fatal("changed old answer")
	}
	f.send(zoneInput{Op: "ack", ID: "out-000000000003"}, "ack")
	id := f.send(assistMessage("new", "核对新答复"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: answer}, "completed")
	f.restart()
	if f.send(inputs[2], "outbox")["parts"].([]string)[0] != "[claude] 第一行\n\n第二行" {
		t.Fatal("new reply not cleaned")
	}
}

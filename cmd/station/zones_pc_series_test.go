package main

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

func TestZonePCSeriesReopen(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":true}`, "")
	in := []string{"甲/同名.txt", "乙/同名.txt", "甲/额外.txt", "丙.txt", "丁.txt", "戊.txt", "未选.txt"}
	data := []string{"first", "second", "extra", "three", "four", "five", "other"}
	sent, paths := multiGetSource(f, "codex", in, data)
	id := sent["id"].(string)
	notice := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if notice["kind"] != "ack" {
		t.Fatal(notice)
	}
	f.send(zoneInput{Op: "ack", ID: notice["id"].(string)}, "ack")
	get := func(i int, name string) zoneInput { return pcObservation(sent, "get", paths[i], pcOutDir+name) }
	first := f.send(get(1, "乙.txt"), "pc-get")
	if first["sha256"] != digestFile([]byte(data[1])) {
		t.Fatal(first)
	}
	f.send(zoneInput{Op: "advance", Seconds: 5}, "flushed")
	more := multiGetInput(sent, paths[5], paths[2], paths[3], paths[4])
	f.send(more, "pc-get")
	f.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
	last := f.send(get(0, "甲.txt"), "pc-get")
	if last["sha256"] != digestFile([]byte(data[0])) || last["job"] != first["job"] || last["sha256"] == first["sha256"] {
		t.Fatal(last)
	}
	turn := f.z.turns[id]
	if len(turn.members) != 6 || turn.members[5].item.ModifiedNS-turn.members[0].item.ModifiedNS != int64(6*time.Second) {
		t.Fatal("selection clocks were lost", turn.members)
	}
	if ready, err := f.z.download(turn); err != nil || ready {
		t.Fatal("early or partial delivery", ready, err)
	}
	if len(f.z.offers) != 0 || turn.decision != nil || len(f.z.dispatch.notes) != 0 {
		t.Fatal("published before stable")
	}
	for _, mode := range []string{"host", "bridge", "history"} {
		t.Run(mode, func(t *testing.T) {
			var g *collectionFlow
			current := id
			switch mode {
			case "history":
				g = hostCycle(t, f, true)
				if len(g.z.turns[id].zipSources) != 6 {
					t.Fatal("history lost paths")
				}
			case "host":
				g = hostCycle(t, f, false)
				current = importedHandoff(g)["id"].(string)
			case "bridge":
				g = nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
				current = importedHandoff(g)["id"].(string)
			}
			if !slices.Equal(g.z.turns[current].members, turn.members) {
				t.Fatal("different names, order, digests or timestamps")
			}
			finishGet(g, current)
			for i, name := range []string{"乙.txt", "戊.txt", "额外.txt", "丙.txt", "丁.txt", "甲.txt"} {
				g.restart()
				action := "notice"
				if i == 0 {
					action = "outbox"
				}
				item := g.send(zoneInput{Op: "dispatch-peek"}, action)
				file := item["attachment"].(*labFile)
				if item["to"] != "主控" || name != file.Name || string(file.Data) != data[[]int{1, 5, 2, 3, 4, 0}[i]] {
					t.Fatal(item)
				}
				g.send(zoneInput{Op: "ack", ID: item["id"].(string)}, "ack")
			}
			g.restart()
			g.reject(zoneInput{Op: "dispatch-peek"})
		})
	}
}

func TestZonePCSeriesAtomic(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":false}`, "")
	sent, paths := multiGetSource(f, "claude", []string{"甲/a.txt", "乙/a.txt", "B.txt", "bad.txt"}, []string{"1", "2", "3", "password=not-a-real-secret"})
	id := sent["id"].(string)
	one := pcObservation(sent, "get", paths[0], pcOutDir+"A.txt")
	two := pcObservation(sent, "get", paths[1], pcOutDir+"二.txt")
	f.send(one, "pc-get")
	turn := f.z.turns[id]
	original := turn.channel
	before := nativeJSON(f.z.history.Events)
	for _, q := range []zoneInput{one,
		pcObservation(sent, "get", paths[0], pcOutDir+"副本.txt"),
		pcObservation(sent, "get", "-f", paths[1], pcOutDir+"a.txt"),
		pcObservation(sent, "--站", "2", "get", paths[1], pcOutDir+"外部.txt"),
		multiGetInput(sent, paths[2], paths[1]),
		multiGetInput(sent, paths[2], paths[3]),
	} {
		f.reject(q)
	}
	if !bytes.Equal(before, nativeJSON(f.z.history.Events)) || turn.channel != original || len(turn.zipSources) != 1 || turn.members != nil {
		t.Fatal("failed selection changed history or files")
	}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(two)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	ret := f.send(multiGetInput(sent, paths[2]+"-missing.txt", strings.TrimSuffix(paths[2], "B.txt")+"missing.txt"), "pc-get")
	if ret["exit_code"] != 1 || turn.channel != original || len(turn.zipSources) != 1 {
		t.Fatal(ret)
	}
	f.send(two, "pc-get")
	f.reject(one)
	f.reject(two)
	if len(turn.members) != 2 || turn.channel == original {
		t.Fatal("append missing")
	}
	f.restart()
	finishGet(f, id)
	for _, action := range []string{"outbox", "notice"} {
		o := f.send(zoneInput{Op: "dispatch-peek"}, action)
		f.send(zoneInput{Op: "ack", ID: o["id"].(string)}, "ack")
	}
	for name, body := range map[string]string{"A.txt": "1", "二.txt": "2"} {
		r := f.send(dispatchMsg("get-"+name, "/取 "+name), "reply")
		if got := r["attachment"].(*labFile); got.Name != name || string(got.Data) != body {
			t.Fatal(r)
		}
	}
	if len(f.z.offers) != 0 || len(f.z.claims) != 2 {
		t.Fatal("unexpected unselected file")
	}
}

func TestZonePCSeriesIntegrity(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{"one.txt", "two.txt", "three.txt"}, []string{"one", "two", "three"})
	q := pcObservation(sent, "get", paths[0])
	f.send(q, "pc-get")
	turn := f.z.turns[q.ID]
	c := turn.channel
	if err := c.server.Publish("one.txt", []byte("bad")); err != nil {
		t.Fatal(err)
	}
	n := len(f.z.history.Events)
	f.reject(pcObservation(sent, "get", paths[1]))
	if turn.channel != c || len(turn.zipSources) != 1 || len(f.z.history.Events) != n {
		t.Fatal("reused changed first output")
	}
	f.restart()
	f.reject(pcObservation(sent, "get", paths[1]))
	finishGet(f, q.ID)
	first := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if string(first["attachment"].(*labFile).Data) != "one" {
		t.Fatal(first)
	}
}

func TestZonePCSeriesHistory(t *testing.T) {
	f := collectionStart(t, false)
	sent, paths := multiGetSource(f, "codex", []string{"a.txt", "b.txt", "c.txt"}, []string{"1", "2", "3"})
	f.send(multiGetInput(sent, paths[0], paths[1]), "pc-get")
	f.send(pcObservation(sent, "get", paths[2]), "pc-get")
	h := f.z.history
	i := len(h.Events) - 1
	if h.Events[i].Outcome.Job.File.Name != "c.txt" || len(h.Events[i].Outcome.Members) != 0 {
		t.Fatal("recorded the previous files again")
	}
	for j := range h.Events {
		h.Events[j].Revision = 26
	}
	if _, e := replayConnectionHistory(t, h); e == nil {
		t.Fatal("revision 26 cannot contain a second successful get")
	}
	h.Events[i].Revision = zoneRevision
	if _, e := replayConnectionHistory(t, h); e != nil {
		t.Fatal(e)
	}
	h.Events[i].Request.Params[1] = "A.txt"
	if _, e := replayConnectionHistory(t, h); e == nil {
		t.Fatal("case collision accepted")
	}
}

func TestZonePCSeriesCap(t *testing.T) {
	f := collectionStart(t, false)
	turn := &zoneTurn{output: &labFile{Name: "0.txt"}, channel: &turnFiles{}}
	for i := range maxPCMembers - 1 {
		name := fmt.Sprintf("%d.txt", i)
		turn.zipSources = append(turn.zipSources, "成果/unpacked-test/"+name)
		var m pcMemberMeta
		m.item.Name = name
		turn.members = append(turn.members, m)
	}
	p := []string{"成果/unpacked-test/last.txt", "成果/unpacked-test/extra.txt"}
	if !f.z.canSelectZIP(turn, p[:1], "") || f.z.canSelectZIP(turn, p, "") {
		t.Fatal("bad combined cap")
	}
	turn.member = "张三"
	if f.z.canSelectZIP(turn, p[:1], "") {
		t.Fatal("group attachment append")
	}
	turn.member = ""
	turn.decision = &wxbridge.FileDecision{Status: "queued"}
	if f.z.canSelectZIP(turn, p[:1], "") {
		t.Fatal("modified an announced selection")
	}
}

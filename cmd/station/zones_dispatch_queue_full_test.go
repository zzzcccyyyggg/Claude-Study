package main

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

const (
	fullPrivate = "[codex] 排队的太多了（5 条），这条没收，稍后再发"
	fullGroup   = "李四：排满了（已经有 5 条在排队），这条没收，等前面的处理完再发"
)

func fillDispatchQueue(f *collectionFlow, group bool) (string, string) {
	f.t.Helper()
	peer, text := "乙方", fullPrivate
	if group {
		peer, text = "项目组", fullGroup
		f.send(controlRoster("主控", "张三", "李四"), "roster")
	} else {
		f.send(turnsRoster("主控", peer), "roster")
	}
	for i := 0; i < 6; i++ {
		q := dispatchMsg(fmt.Sprintf("queue-%d", i), fmt.Sprintf("@codex 核对第%d条", i))
		q.Message.Title = peer
		if group {
			// Two authorized speakers keep the group rate limit intact.
			q.Message.Title, q.Message.Text, q.Message.Sender = "项目组(3)", fmt.Sprintf("@助手 核对第%d条", i), []string{"张三", "李四"}[i%2]
		}
		if i < 5 {
			if r := f.send(q, "forward"); r["position"] != i+1 {
				f.t.Fatal(r)
			}
		} else if r := f.send(q, "reply"); r["reason"] != "queue_full" || r["to"] != peer || r["text"] != text || r["id"] != nil {
			f.t.Fatal(r)
		}
	}
	if len(f.z.turns) != 5 || len(f.z.queue.Pending()) != 5 {
		f.t.Fatal("refusal created a business request")
	}
	n := 5
	if group {
		n = 1
	}
	if !f.z.legacyV21 {
		n++
	}
	if f.z.sendCount() != n {
		f.t.Fatalf("send count %d, want %d", f.z.sendCount(), n)
	}
	for i := 0; i < 5; i++ {
		note := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
		kind := "ack"
		if i > 0 {
			kind = "queued"
		}
		if note["kind"] != kind || note["to"] != peer || note["request"] == "" {
			f.t.Fatal(note)
		}
		f.send(zoneInput{Op: "ack", ID: note["id"].(string)}, "ack")
		if group {
			break
		}
	}
	return peer, text
}

func checkDispatchFull(f *collectionFlow, peer, text string) row {
	f.t.Helper()
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["kind"] != "queue-full" || n["request"] != "" || n["to"] != peer || n["id"] == "" || !slices.Equal(n["parts"].([]string), []string{text}) {
		f.t.Fatal(n)
	}
	return n
}

func TestDispatchQueueFullRoundTrip(t *testing.T) {
	for _, group := range []bool{false, true} {
		t.Run(fmt.Sprintf("group=%t", group), func(t *testing.T) {
			f := collectionStart(t, false)
			peer, text := fillDispatchQueue(f, group)
			f.restart()
			n := checkDispatchFull(f, peer, text)
			f.restart()
			if !reflect.DeepEqual(n, checkDispatchFull(f, peer, text)) {
				t.Fatal("presented receipt changed on restart")
			}
			tree := turnsSnapshot(f)
			items, e := nativeList[nativeReply](tree[completedSendq], 256)
			if e != nil || len(items) != 1 || items[0].ID == "" || items[0] != (nativeReply{ID: items[0].ID, To: peer, Text: text}) {
				t.Fatal("not a plain sendq refusal", items, e)
			}
			m, e := readNativeIndex(tree)
			if e != nil || len(m.QueueFull) != 1 {
				t.Fatal(e, m)
			}
			binding := m.QueueFull[items[0].ID]
			if binding.Peer != peer || binding.Slot == "" || binding.Target != "codex" || group != (binding.Member == "李四") {
				t.Fatal(binding)
			}
			restored := nativeStoreFlow(t, nativeFresh(t, tree))
			restored.restart()
			for _, g := range []*collectionFlow{restored, hostCycle(t, f, false), hostCycle(t, f, true)} {
				note := checkDispatchFull(g, peer, text)
				if len(g.z.queue.Pending()) != 5 || g.z.sendCount() != 1 {
					t.Fatal("lost input queue or warning")
				}
				ack := zoneInput{Op: "ack", ID: note["id"].(string)}
				g.send(ack, "ack")
				g.restart()
				g.reject(ack)
				g.reject(zoneInput{Op: "dispatch-peek"})
			}
		})
	}
}

func TestDispatchQueueFullRevoked(t *testing.T) {
	for _, group := range []bool{false, true} {
		f := collectionStart(t, false)
		peer, text := fillDispatchQueue(f, group)
		g := hostCycle(t, f, false)
		n := checkDispatchFull(g, peer, text)
		g.send(controlRoster("主控", "张三"), "roster")
		g.restart()
		g.reject(zoneInput{Op: "ack", ID: n["id"].(string)})
		g.reject(deliveryObservation(n, 0, deliveryTextSeen(peer, text)))
		g.reject(zoneInput{Op: "dispatch-peek"})
		if g.z.sendCount() != 0 {
			t.Fatal("revoked notice retained")
		}
	}
}

func TestDispatchQueueFullOrderedDrain(t *testing.T) {
	f := collectionStart(t, false)
	peer, text := fillDispatchQueue(f, false)
	id := f.send(collectionMsg("separate"), "forward")["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Answer: strings.Repeat("合成段落", 420) + "结束。"}, "completed")
	n := checkDispatchFull(f, peer, text)
	if f.z.sendCount() != 3 {
		t.Fatal("warning or split answer lost")
	}
	expectDrain(f, deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "主控"}), "retry", false, 0)
	f.restart()
	expectDrain(f, deliveryObservation(n, 0, deliveryTextSeen(peer, text)), "sent", true, 1500)
	body := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if body["to"] != "主控" || len(body["parts"].([]string)) != 2 {
		t.Fatal(body)
	}
	for i, p := range body["parts"].([]string) {
		f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
		expectDrain(f, deliveryObservation(body, i, deliveryTextSeen("主控", p)), "sent", i == 1, 1500)
		f.restart()
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestDispatchQueueFullLegacyReplay(t *testing.T) {
	f := collectionStart(t, false)
	f.z.legacyV21 = true
	peer, text := fillDispatchQueue(f, false)
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 21
	}
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	q := collectionMsg("fresh")
	q.Message.Title = peer
	if r := f.send(q, "reply"); r["reason"] != "queue_full" {
		t.Fatal(r)
	}
	f.restart()
	checkDispatchFull(f, peer, text)
	if f.z.sendCount() != 1 {
		t.Fatal("v21 refusal was also requeued")
	}
}

func TestDispatchQueueFullSeedRevision(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		f := collectionStart(t, false)
		f.z.legacyV21 = legacy
		peer, text := fillDispatchQueue(f, false)
		bridge := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(f)))
		for _, g := range []*collectionFlow{bridge, hostCycle(t, f, false)} {
			h := *g.z.history
			if len(h.Events) != 0 || h.SeedRevision < 22 {
				t.Fatal("expected an ordinary directory seed")
			}
			h.SeedRevision = 21
			snapshot, err := h.checkpoint()
			if err != nil {
				t.Fatal(err)
			}
			z, err := restoreZones(t.Context(), snapshot["snapshot"].([]byte))
			if !legacy {
				if err == nil {
					z.close()
					t.Fatal("v21 seed accepted a queue-full marker")
				}
				continue
			}
			if err != nil {
				t.Fatal("ordinary v21 directory no longer opens", err)
			}
			t.Cleanup(z.close)
			loaded := &collectionFlow{t, z}
			loaded.reject(zoneInput{Op: "dispatch-peek"})
			msg := collectionMsg("after-upgrade")
			msg.Message.Title = peer
			loaded.send(msg, "reply")
			loaded.restart()
			checkDispatchFull(loaded, peer, text)
		}
	}
}

func TestDispatchQueueFullMetadata(t *testing.T) {
	f := collectionStart(t, false)
	peer, text := fillDispatchQueue(f, true)
	tree := turnsSnapshot(f)
	for _, bad := range []string{"peer", "member", "target", "slot", "orphan", "text", "kind", "old"} {
		cp := maps.Clone(tree)
		m, e := readNativeIndex(cp)
		if e != nil {
			t.Fatal(e)
		}
		rows, e := nativeList[nativeReply](cp[completedSendq], 256)
		if e != nil || len(rows) != 1 {
			t.Fatal(rows, e)
		}
		id := rows[0].ID
		q := m.QueueFull[id]
		switch bad {
		case "peer":
			q.Peer = "主控"
		case "member":
			q.Member = "张三"
		case "target":
			q.Target = "claude"
		case "slot":
			q.Slot = "1"
		case "orphan":
			id = "unbound"
		case "text":
			rows[0].Text += "！"
		case "kind":
			rows[0].Kind = "queue-full"
		}
		m.QueueFull[id] = q
		cp[completedSendq] = nativeJSON(rows)
		delete(cp, "snapshot.json")
		m.seal(cp)
		g := collectionStart(t, false)
		g.z.legacyV21 = bad == "old"
		if g.z.loadBridgeSeed(&bridgeSeed{Files: cp}) == nil {
			t.Fatal("accepted invalid binding", bad)
		}
	}
	// Without the side index, identical plain text is just a native notice.
	bare := maps.Clone(tree)
	delete(bare, "snapshot.json")
	g := nativeStoreFlow(t, nativeFresh(t, bare))
	r := g.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if r["kind"] != "notice" || r["to"] != peer || !slices.Equal(r["parts"].([]string), []string{text}) {
		t.Fatal(r)
	}
}

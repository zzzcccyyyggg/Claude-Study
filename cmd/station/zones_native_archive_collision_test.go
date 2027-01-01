package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

// Occupy exactly the next logical unsent name inside this session's private
// scratch store. No path manipulation, permissions change or production hook.
func reserveUnsentName(t *testing.T, z *zoneSession, to string) func(bool) {
	t.Helper()
	if err := z.openReplyArchive(); err != nil {
		t.Fatal(err)
	}
	a := &z.archive
	serial := a.serial
	name := fmt.Sprintf("%s-%06x.txt", z.now.UTC().Format("20060102-150405"), uint64(z.allocation)<<32|(serial+1))
	label := archiveLabel(to)
	const marker = "原有临时内容"
	if err := a.disk.WriteText(label, "unsent", name, marker); err != nil {
		t.Fatal(err)
	}
	if err := a.disk.WriteText(label, "unsent", name, "不可覆盖"); !errors.Is(err, os.ErrExist) {
		t.Fatal("expected exclusive write refusal", err)
	}
	return func(attempted bool) {
		t.Helper()
		want := serial
		if attempted {
			want++
		}
		got, err := a.disk.Read(label, "unsent", name)
		if err != nil || string(got) != marker || len(a.disk.Entries()) != 1 || len(a.records) != 0 ||
			z.unsentCount() != 0 || a.serial != want || z.archiveFault != attempted {
			t.Fatal("collision changed an existing file or published a failed archive", err)
		}
	}
}

type archiveTestFailure func(*testing.T, *zoneSession, string) func(bool)

func TestNativeArchiveCollision(t *testing.T) {
	runUnsentFailure(t, reserveUnsentName, "", "answer", "ack", "notice")
}

// Run identical public observations and persistence checks for each cause.
// The callback arms the fault after the first retry and validates the result.
func runUnsentFailure(t *testing.T, prepare archiveTestFailure, kinds ...string) {
	for _, group := range []bool{false, true} {
		for _, kind := range kinds {
			item := nativeReply{ID: "abcdef123456", To: "乙方", Text: "[codex] 核对完毕", Target: "codex", Kind: kind}
			if group {
				item.To, item.Text = "合成组", "甲：核对完毕"
			}
			tree := wxbridge.BridgeTree{
				nativeControl:             []byte(`{"contacts":[{"name":"主控"},{"name":"乙方"}],"groups":[{"name":"合成组","self":"助手","agent":"codex","members":["甲"]}]}`),
				nativeRoot + "sendq.json": nativeJSON([]nativeReply{item}),
			}
			name := fmt.Sprintf("group=%t/kind=%s", group, kind)
			t.Run("live/"+name, func(t *testing.T) { liveArchiveFailure(t, tree, item, group, prepare) })
			t.Run("stored/"+name, func(t *testing.T) { storedArchiveFailure(t, tree, item, prepare) })
		}
	}
}

func liveArchiveFailure(t *testing.T, tree wxbridge.BridgeTree, item nativeReply, group bool, prepare archiveTestFailure) {
	z, err := newZones()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(z.close)
	z.now = time.Unix(1700000000, 0).UTC()
	if err := z.loadBridgeSeed(&bridgeSeed{Files: tree}); err != nil {
		t.Fatal(err)
	}
	g := &collectionFlow{t, z}
	peek := zoneInput{Op: "dispatch-peek"}
	head := g.send(peek, "notice")
	if head["to"] != item.To || head["parts"].([]string)[0] != item.Text {
		t.Fatal("wrong queued reply")
	}
	check := prepare(t, z, item.To)
	wrong := deliveryObservation(head, 0, wxbridge.ChatEvidence{Title: "其他会话"})
	expectDrain(g, wrong, "retry", false, 0)
	check(false)
	if r := expectDrain(g, wrong, "failed", true, 0); r["reason"] != "switch" {
		t.Fatal(r)
	}
	plain := item.Kind == "" || item.Kind == "answer"
	check(plain)
	g.reject(wrong)
	g.reject(zoneInput{Op: "unsent", ID: wrong.ID})
	status := g.send(zoneInput{Op: "delivery-status"}, "delivery-status")
	if problems := status["problems"].([]string); len(problems) != 1 || problems[0] != "send-failed" || status["unsent"] != 0 {
		t.Fatal(status)
	}
	if entries := g.send(zoneInput{Op: "archive-list", Mode: "unsent"}, "archive-list")["entries"].([]row); len(entries) != 0 {
		t.Fatal("uncommitted file visible")
	}
	notices := []row{}
	if plain {
		n := g.send(peek, "notice")
		to, prefix := item.To, ""
		if group {
			to, prefix = "主控", "[群「合成组」] "
		}
		parts := n["parts"].([]string)
		if n["kind"] != "delivery-issue" || n["to"] != to || len(parts) != 1 ||
			parts[0] != prefix+"有一条答复发到微信时没能确认发出去（切不到这个对话），全文也没能存下来。发 /桥 看微信桥的状态" {
			t.Fatal(n)
		}
		notices = append(notices, row{"to": n["to"], "text": parts[0]})
		fail := deliveryObservation(n, 0, wxbridge.ChatEvidence{Title: "其他会话"})
		expectDrain(g, fail, "retry", false, 0)
		expectDrain(g, fail, "failed", true, 0)
		check(true)
	}
	g.reject(peek)
	// Expose this synthetic result to the independent Python comparator.
	t.Logf("archive-collision %s", nativeJSON(row{"item": item, "attempted": z.archiveFault,
		"problems": status["problems"], "unsent": status["unsent"], "notices": notices}))
}

func storedArchiveFailure(t *testing.T, tree wxbridge.BridgeTree, item nativeReply, prepare archiveTestFailure) {
	dir := nativeFresh(t, tree)
	z := nativeStoreFlow(t, dir).z
	event := func(q zoneInput, action string) row {
		t.Helper()
		r, err := z.persistEvent(t.Context(), q)
		if err != nil || r["action"] != action {
			t.Fatal(q.Op, r, err)
		}
		return r
	}
	read := func() []byte {
		t.Helper()
		raw, err := z.store.ReadBytes("session.json")
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	reopen := func() {
		t.Helper()
		z.close()
		if err := z.store.Close(); err != nil {
			t.Fatal(err)
		}
		z = nativeStoreFlow(t, dir).z
	}
	peek := zoneInput{Op: "dispatch-peek"}
	head := event(peek, "notice")
	wrong := deliveryObservation(head, 0, wxbridge.ChatEvidence{Title: "其他会话"})
	check := prepare(t, z, item.To)
	if r := event(wrong, "drained"); r["status"] != "retry" || r["done"] != false {
		t.Fatal(r)
	}
	check(false)
	before, count := read(), len(z.history.Events)
	r, err := z.persistEvent(t.Context(), wrong)
	unchanged := bytes.Equal(before, read())
	plain := item.Kind == "" || item.Kind == "answer"
	check(plain)
	if plain {
		if r != nil || err == nil || !strings.Contains(err.Error(), "存档写入失败") ||
			!z.fenced || !z.history.full || len(z.history.Events) != count || !unchanged {
			t.Fatal("archive write refusal was committed", r, err)
		}
		for _, q := range []zoneInput{peek, wrong, {Op: "delivery-status"}} {
			if out, err := z.persistEvent(t.Context(), q); out != nil || !errors.Is(err, errRestore) {
				t.Fatal("uncommitted session accepted another event", out, err)
			}
		}
		if !bytes.Equal(before, read()) {
			t.Fatal("fenced events changed the previous commit")
		}
	} else if err != nil || r["status"] != "failed" || r["done"] != true || z.fenced || z.history.full ||
		len(z.history.Events) != count+1 || unchanged {
		t.Fatal("exempt row did not commit", r, err)
	}
	reopen()
	if plain {
		// No automatic retry on reopen. Resubmit only the failed synthetic
		// observation against the same receipt after the failure is gone.
		if !bytes.Equal(before, read()) || z.unsentCount() != 0 || len(z.delivery.problems) != 0 ||
			!bytes.Equal(nativeJSON(head), nativeJSON(event(peek, "notice"))) {
			t.Fatal("restart did not restore the first attempt")
		}
		if out := event(wrong, "drained"); out["status"] != "failed" || out["done"] != true {
			t.Fatal(out)
		}
		reopen()
		if out := event(zoneInput{Op: "unsent", ID: wrong.ID}, "unsent"); out["to"] != item.To || out["text"] != item.Text {
			t.Fatal("recovered archive differs from original segment")
		}
		n := event(peek, "notice")
		if n["kind"] != "delivery-issue" || !strings.Contains(n["parts"].([]string)[0], "unsent/") || z.unsentCount() != 1 {
			t.Fatal("missing recovery notice", n)
		}
		event(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	} else if z.unsentCount() != 0 {
		t.Fatal("exempt row created an archive")
	}
	if r, err := z.persistEvent(t.Context(), peek); err == nil || r != nil {
		t.Fatal("unexpected second delivery", r, err)
	}
	if len(z.delivery.problems) != 1 || z.delivery.problems[0] != "send-failed" {
		t.Fatal("lost or duplicated the failure")
	}
	t.Logf("archive-collision %t", unchanged)
}

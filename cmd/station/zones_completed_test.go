package main

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

// The early acknowledgment can already have been delivered. No timing
// record, original request or active station is needed to restore the reply.
func TestCompletedAfterEarlyAck(t *testing.T) {
	f := deferredFlow(t)
	d := deferredZIP(f, "codex", "样本.txt", "先确认收到，之后再打包")
	peek := zoneInput{Op: "dispatch-peek"}
	ack := f.send(peek, "notice")
	if ack["kind"] != "ack" {
		t.Fatal(ack)
	}
	f.send(zoneInput{Op: "ack", ID: ack["id"].(string)}, "ack")
	data := d.download(f, "交付.zip")
	text := strings.Repeat("示例说明。", 705) + "最后一句。"
	f.send(assistCommand(d.id, text), "assistant")
	parts, truncated := f.z.splitReply(text, f.z.turns[d.id])
	if truncated || len(parts) != 3 {
		t.Fatal("wrong fixture length", len(parts))
	}
	f.send(peek, "waiting")
	f.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	original := turnsSnapshot(f)
	key := nativeRoot + "sendq.json"
	rows, e := nativeList[nativeReply](original[key], 256)
	if e != nil || len(rows) != 3 || rows[0].Times != nil {
		t.Fatal("restored a previously acknowledged timer")
	}
	g := nativeStoreFlow(t, nativeFresh(t, original))
	g.send(peek, "waiting")
	g.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	g.send(peek, "waiting")
	// Repeating the directory transition must preserve the same segments,
	// even if the fresh session allocated different in-memory request IDs.
	again := turnsSnapshot(g)
	if !bytes.Equal(again[key], original[key]) {
		t.Fatal("reply IDs, parts or timers changed")
	}
	h := nativeStoreFlow(t, nativeFresh(t, again))
	h.send(zoneInput{Op: "advance", Seconds: 2}, "flushed")
	wait := h.send(peek, "waiting")
	h.reject(assistCommand(wait["request"].(string), "不能重复答复"))
	h.restart()
	h.send(zoneInput{Op: "advance", Seconds: 1}, "flushed")
	n := h.send(peek, "outbox")
	if n["request"] != wait["request"] || !slices.Equal(n["parts"].([]string), append(parts, expectedOffer("交付.zip", len(data)))) {
		t.Fatal("lost previous reply or offer")
	}
	h.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	c := h.send(dispatchMsg("claim-after-ack", "/取 交付.zip"), "reply")
	if file, ok := c["attachment"].(*labFile); !ok || !bytes.Equal(file.Data, data) {
		t.Fatal("changed file")
	}
	h.reject(peek)
}

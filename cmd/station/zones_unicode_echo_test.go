package main

import (
	"bytes"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"wscompute/orca"
)

func echoScreen(f *collectionFlow, id, next string, lines ...string) orca.Transition {
	f.t.Helper()
	dispatchFrame(f, id, "wait", "after", `{"ok":true,"result":{"wait":{"satisfied":true,"status":"running"}}}`)
	lines = append(lines, "› Ask Codex to do anything", "90% context left")
	envelope := row{"ok": true, "result": row{"terminal": row{"source": "screen", "tail": lines}}}
	return dispatchFrame(f, id, "after", next, string(nativeJSON(envelope)))
}

func echoReply(f *collectionFlow, id, want string) {
	f.t.Helper()
	item := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	if item["request"] != id || item["to"] != "主控" || !slices.Equal(item["parts"].([]string), []string{"[codex] " + want}) ||
		item["attachment"] != nil || item["file"] != nil {
		f.t.Fatalf("incorrect reply %v", item)
	}
	f.send(zoneInput{Op: "ack", ID: item["id"].(string)}, "ack")
}

func TestUnicodeEchoSelection(t *testing.T) {
	for _, tc := range []struct {
		name, question, echo, want string
		changed                    bool
	}{
		{"number", "比较①和②", "比较1和2", "比较①和②。① 更小。", true},
		{"unit", "报价25㎏", "报价25kg", "总计 25㎏，原始标记 ③。", true},
		{"composed", "cafe\u0301价格", "CAFÉ 价格", "两种写法 café 和 cafe\u0301。", true},
		{"korean", "韩文가", "韩文가", "保留 가 和 가。", true},
		{"context", "统计ΟΣ", "统计ος", "原文 ΟΣ。", true},
		{"dot", "İ份", "i\u0307份", "İ 和 i 的区别。", true},
		{"second-line", "请核对\n附件①", "请核对\n附件1", "附件①没问题。", true},
		{"ordinary", "比较①和②", "比较①和②", "比较①和②", false},
		{"fullwidth", "价格ＡＢＣ", "价格abc", "宽字 ＡＢＣ。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := collectionStart(t, false)
			r := f.send(dispatchMsg("ask", "@codex "+tc.question), "forward")
			if r["body"] != tc.question {
				t.Fatal("input changed", r)
			}
			id := r["id"].(string)
			dispatchSend(f, id, false)
			lines := append([]string{"• 上一问回放 data/transfer/out/上一问.txt"}, strings.Split("› "+tc.echo, "\n")...)
			next := echoScreen(f, id, "completed", append(lines, "• "+tc.want)...)
			if next.EchoChanged != tc.changed || bytes.Contains(nativeJSON(next), []byte("Echo")) {
				t.Fatal("incorrect or exposed comparison state", next)
			}
			h := f.z.history.Events
			for i, r := range h {
				if r.UnicodeEcho != (tc.changed && i == len(h)-1) {
					t.Fatal("incorrect history flag", i)
				}
			}
			f.restart()
			echoReply(f, id, tc.want)
			f.reject(zoneInput{Op: "dispatch-peek"})
			f.restart()
			f.reject(zoneInput{Op: "dispatch-peek"})
		})
	}
}

func TestUnicodeEchoGracePeriod(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(dispatchMsg("grace", "@codex 比较①和②"), "forward")["id"].(string)
	dispatchSend(f, id, false)
	first := echoScreen(f, id, "wait", "› 比较1和2")
	if !first.EchoChanged || first.Delay != 3 {
		t.Fatal("early empty screen consumed as an answer", first)
	}
	f.restart()
	f.reject(zoneInput{Op: "peek"})
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	echoScreen(f, id, "completed", "› 比较1和2", "• 比较①和②后，见 data/transfer/out/本轮.txt")
	f.restart()
	echoReply(f, id, "比较①和②后，见 data/transfer/out/本轮.txt")
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["to"] != "主控" || !strings.Contains(n["parts"].([]string)[0], "本轮.txt") {
		t.Fatal("lost actual mention", n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestUnicodeEchoFixture(t *testing.T) {
	// The synthetic assistant generates its own comparison key, not the
	// observed terminal's text. Its short "i份" stands for the entire prompt.
	f := collectionStart(t, false)
	id := f.send(dispatchMsg("fixture", "@codex İ份"), "forward")["id"].(string)
	f.send(assistCommand(id, ""), "assistant")
	f.send(assistCommand(id, "保留原始字形 İ。"), "assistant")
	f.restart()
	echoReply(f, id, "保留原始字形 İ。")
	for _, r := range f.z.history.Events {
		if r.UnicodeEcho {
			t.Fatal("marked a generated fixture screen")
		}
	}
}

func TestUnicodeEchoHistory44(t *testing.T) {
	f := collectionStart(t, false)
	id := f.send(dispatchMsg("ask", "@codex 比较①和②"), "forward")["id"].(string)
	dispatchSend(f, id, false)
	echoScreen(f, id, "completed", "• 上一问回放", "› 比较1和2", "• ① 和 ② 是两个项目。")
	h := f.z.history
	reject := func() {
		t.Helper()
		r, err := h.checkpoint()
		if err != nil {
			t.Fatal(err)
		}
		if z, err := restoreZones(t.Context(), r["snapshot"].([]byte)); err == nil {
			z.close()
			t.Fatal("accepted comparison flag inconsistent with the receipt")
		}
	}
	// Exact result of the final after frame in the frozen .77 station.
	old, err := hex.DecodeString("ec009e341c550dac2b77cccf8d2adbecf8ecad4e926e906b530fa468374921cb")
	if err != nil {
		t.Fatal(err)
	}
	r := &h.Events[len(h.Events)-1]
	if !r.UnicodeEcho || r.Revision != 44 || r.Result == [32]byte(old) {
		t.Fatal("comparison flag not bound to the reply")
	}
	r.UnicodeEcho = false
	reject()
	r.Result = [32]byte(old)
	r.UnicodeEcho = true
	reject()
	r.UnicodeEcho = false
	prefix := nativeJSON(h.Events)
	f.restart()
	echoReply(f, id, "上一问回放\n› 比较1和2\n① 和 ② 是两个项目。")
	f.send(zoneInput{Op: "advance", Seconds: 601}, "flushed")
	later := f.send(dispatchMsg("later", "@codex 统计③项"), "forward")["id"].(string)
	dispatchSend(f, later, false)
	echoScreen(f, later, "completed", "• 上次内容", "› 统计3项", "• 已统计③项。")
	f.restart()
	if !bytes.Equal(prefix, nativeJSON(f.z.history.Events[:len(h.Events)])) {
		t.Fatal("changed old history")
	}
	echoReply(f, later, "已统计③项。")
	h = f.z.history
	h.Events[0].UnicodeEcho = true
	reject()
}

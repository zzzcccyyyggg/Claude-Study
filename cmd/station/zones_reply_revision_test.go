package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"wscompute/wxbridge"
)

// The v24 digests below were captured from the 590f2ee executable with
// -offline-zones-log and the synthetic messages shown in the tests.
func replyHistory24(t *testing.T, inputs []zoneInput, hashes []string) *collectionFlow {
	t.Helper()
	h := &zoneHistory{Version: 1, QueueClock: true, Epoch: time.Unix(1700000000, 0).UTC()}
	if len(inputs) != len(hashes) {
		t.Fatal("bad v24 test setup")
	}
	for i, q := range inputs {
		data, err := hex.DecodeString(hashes[i])
		if err != nil || len(data) != 32 {
			t.Fatal("invalid v24 receipt")
		}
		h.Events = append(h.Events, zoneRecord{Dispatch: true, Revision: 24, Request: q, Result: [32]byte(data)})
	}
	before := nativeJSON(h.Events)
	f, err := replayConnectionHistory(t, h)
	if err != nil {
		t.Fatal(err)
	}
	if f.z.legacyV24 || !bytes.Equal(before, nativeJSON(f.z.history.Events)) {
		t.Fatal("v24 replay changed a receipt or left compatibility enabled")
	}
	return f
}

// Require precisely the expected text at the current head. Only the matching
// notice is confirmed. An early task acknowledgement or file is never consumed.
func confirmTextReply(f *collectionFlow, inline row) string {
	f.t.Helper()
	text, ok := inline["text"].(string)
	if !ok || text == "" || inline["action"] != "reply" || inline["to"] == nil {
		f.t.Fatal("expected an immediate text reply", inline)
	}
	note := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	id, ok := note["id"].(string)
	if !ok || id == "" || note["kind"] != "reply" || note["request"] != "" || note["to"] != inline["to"] ||
		note["file"] != nil || note["attachment"] != nil || !slices.Equal(note["parts"].([]string), []string{text}) {
		f.t.Fatal("unexpected queue head", note, inline)
	}
	ack := f.send(zoneInput{Op: "ack", ID: id}, "ack")
	if ack["id"] != id {
		f.t.Fatal(ack)
	}
	return id
}

func checkUnconfiguredClaim(t *testing.T, out row) {
	t.Helper()
	if out["action"] != "reply" || out["command"] != "get" || out["reason"] != "not-configured" ||
		out["to"] != "主控" || out["text"] != wxbridge.OutputFailure("", "not-configured", false) ||
		out["attachment"] != nil || out["receipt"] != nil || out["file"] != nil || out["name"] != nil {
		t.Fatal("expected only a private file channel notice", out)
	}
}

func confirmUnconfiguredClaim(f *collectionFlow, id, text string) {
	f.t.Helper()
	denied := f.send(dispatchMsg(id, text), "reply")
	checkUnconfiguredClaim(f.t, denied)
	confirmTextReply(f, denied)
}

func TestReplyRevisionFiles(t *testing.T) {
	f := replyHistory24(t, []zoneInput{
		{Op: "file-unlink"}, assistMessage("0", "/取 old.txt"), assistMessage("1", "/文件"),
	}, []string{
		"4e26f8529aa1fbf902c0b7dec55c8ee070b186d950713554fd9fd10a88d43cdc",
		"20941b7a79fa8b979376cd5594433deb66e8926d8fe11e02ee711561c17c799a",
		"20941b7a79fa8b979376cd5594433deb66e8926d8fe11e02ee711561c17c799a",
	})
	peek := zoneInput{Op: "dispatch-peek"}
	f.reject(peek)
	if got := f.send(assistMessage("journal", "/文件"), "drop"); got["reason"] != "unavailable" || got["text"] != nil {
		t.Fatal("exposed the file journal", got)
	}
	f.reject(peek)
	first := f.send(assistMessage("empty", "/取"), "reply")
	checkUnconfiguredClaim(t, first)
	second := f.send(assistMessage("named", "/取 old.txt"), "reply")
	checkUnconfiguredClaim(t, second)
	f.restart()
	if confirmTextReply(f, first) == confirmTextReply(f, second) {
		t.Fatal("duplicate identifier for separate queries")
	}
	f.restart()
	f.reject(peek)
	if len(f.z.slots) != 0 || len(f.z.offers) != 0 || len(f.z.claims) != 0 {
		t.Fatal("queried a station or offered files while unlinked")
	}
}

func TestReplyRevision24(t *testing.T) {
	var inputs []zoneInput
	for i, cmd := range []string{"/帮助", "/列表", "/新", "/状态", "/停", "/模型", "/桥", "/文件", "/不认识", "@codex", "/暂停", "/继续"} {
		inputs = append(inputs, assistMessage(fmt.Sprint(i), cmd))
	}
	group := func(id string) zoneInput {
		return zoneInput{Op: "message", Message: &wxbridge.Event{
			ID: id, Side: "L", Title: "项目组(3)", Sender: "张三", Text: "@助手 /帮助",
		}}
	}
	inputs = append(inputs, group("g"))
	f := replyHistory24(t, inputs, []string{
		"4ed3722fc7cc105c36b9fbe5940b2c36d4e6fd6ba9a2f126c175574ace8c7c82",
		"7d0e1dffd005b37e46af395c4fc643990f7e8b5eb2025915664efb56eb42a4d8",
		"a05072bcdf16edaa94a2e73a87ba363ae60e990780f9034b1ce38305f5dc4a35",
		"fba35b1dc7e6aac72378426f1e0644c5fe539bfb93c74d6e08a51e60c00b92e0",
		"0bc6c6d316d02ffaa0b31aa48b4f44bf877eadda254eeb1d7124ae51524cb015",
		"f0d29c4ef46cfdaecbef6e9b76f84162834ae39d5419020f2c244dc84d5272b3",
		"0c4027b05220086360cd6ae0b45ffaac4b7d629da1737b701dacfa7cff30bcb2",
		"cf4b82b3971ccc584abbdedd74fa2b2c75ca7487cdfdbbabe336a9639dfc9770",
		"54b55b67516f12b2a580b2420a020f50c2ff4de5c46d37d99f9beaa212d1b58f",
		"6cb5542b86aaf31d7fdd1197fd5248f9e02ad9778afa133e5f1be72675e029a5",
		"e5be444f3d39b283ee1876799b1695a917efeb0f9fe8504945f2590f9f017792",
		"0e0c89ce5584157b0126193b30a094e4ecbd14cab47b17b747a554d963617ddb",
		"bef628eb66edc3ff3ae2f2df7e5f68a86cd65c65da77ccb851e50932d33bf72a",
	})
	before := nativeJSON(f.z.history.Events)
	if f.z.sendCount() != 0 {
		t.Fatal("historical commands backfilled notices")
	}
	f.reject(zoneInput{Op: "dispatch-peek"})
	pause := f.send(assistMessage("pause", "/暂停"), "reply")
	if pause["command"] != "pause" || f.z.sendCount() != 0 {
		t.Fatal(pause)
	}
	resume := f.send(assistMessage("resume", "/继续"), "reply")
	denied := f.send(group("new-group"), "reply")
	if resume["to"] != "主控" || denied["to"] != "项目组" || f.z.sendCount() != 2 {
		t.Fatal(resume, denied)
	}
	f.restart()
	first := confirmTextReply(f, resume)
	f.restart()
	f.reject(zoneInput{Op: "ack", ID: first})
	if confirmTextReply(f, denied) == first {
		t.Fatal("reused a receipt ID")
	}
	f.restart()
	f.reject(zoneInput{Op: "dispatch-peek"})
	records := f.z.history.Events
	if !bytes.Equal(before, nativeJSON(records[:len(inputs)])) || records[len(inputs)].Revision != zoneRevision {
		t.Fatal("v24 command history changed")
	}
	records[len(records)-1].Revision = 24
	if _, err := replayConnectionHistory(t, f.z.history); err == nil {
		t.Fatal("accepted revision downgrade")
	}
}

func TestReplyRevisionOCR(t *testing.T) {
	q := assistMessage("ocr", "")
	q.Message.OCR = "等确认"
	peek := zoneInput{Op: "dispatch-peek"}
	fail := zoneInput{Op: "drain", ID: "notice-bridge-0-1", Mode: "error"}
	inputs := []zoneInput{q, assistMessage("before", "/帮助"), peek, fail, fail}
	hashes := []string{
		"39fd66c09cad2684c21339d8a87eb3fd40f30071a1e2fd760380eafe7058c883",
		"4ed3722fc7cc105c36b9fbe5940b2c36d4e6fd6ba9a2f126c175574ace8c7c82",
		"7d7e1ecf1a3b576b5c452db6ffa29758ce49e204bd8cd0ab26fcd2d6f04fcd8c",
		"717d3c1d9c83110863e393b3eb1048d63e531f4052142adfc2f85868c2ceab9d",
		"0ae7c6af2b5d0380c045cbe7b9f3481b9fa2f5e72112cbbc98a36db0161153bc",
	}
	f := replyHistory24(t, inputs[:3], hashes[:3])
	current := f.send(assistMessage("after", "/帮助"), "reply")
	f.restart()
	old := f.send(peek, "notice")
	if f.z.sendCount() != 2 || old["kind"] != "confirm-prompt" || old["to"] != "主控" {
		t.Fatal("lost or duplicated the original prompt", old)
	}
	f.send(zoneInput{Op: "ack", ID: old["id"].(string)}, "ack")
	if confirmTextReply(f, current) == old["id"] {
		t.Fatal("stale receipt")
	}
	f.restart()
	f.reject(peek)
	if out := f.send(assistMessage("confirm", "/确认"), "forward"); out["body"] != "等确认" {
		t.Fatal("old pending message was not preserved", out)
	}

	// Two failed v24 attempts ended without an archive or warning. If only
	// the retry is a new event, v25 preserves the text and warns once.
	unsent := zoneInput{Op: "unsent", ID: fail.ID}
	finished := replyHistory24(t, inputs, hashes)
	finished.reject(unsent)
	finished.reject(peek)
	retry := replyHistory24(t, inputs[:4], hashes[:4])
	expectDrain(retry, fail, "failed", true, 0)
	retry.restart()
	retry.reject(fail)
	saved := retry.send(unsent, "unsent")
	if saved["to"] != "主控" || saved["text"] != old["parts"].([]string)[0] {
		t.Fatal("lost the interrupted confirmation", saved)
	}
	issue := deliveryIssue(retry, "unsent/")
	retry.send(zoneInput{Op: "ack", ID: issue["id"].(string)}, "ack")
	retry.restart()
	retry.reject(peek)
}

func TestReplyRevisionSecondary(t *testing.T) {
	query := func(id, text string) zoneInput {
		q := assistMessage(id, text+" 项目组")
		q.Message.Title = "乙方"
		return q
	}
	f := replyHistory24(t, []zoneInput{
		turnsRoster("主控", "乙方"), query("s", "/状态"), query("t", "/停"),
	}, []string{
		"9d7253fd0157de5c9d0aee2d88740d5be130f3fefd88d3dfe5b716e2a46a19ad",
		"20941b7a79fa8b979376cd5594433deb66e8926d8fe11e02ee711561c17c799a",
		"20941b7a79fa8b979376cd5594433deb66e8926d8fe11e02ee711561c17c799a",
	})
	peek := zoneInput{Op: "dispatch-peek"}
	f.reject(peek)
	status := f.send(query("status", "/状态"), "reply")
	stop := f.send(query("stop", "/停"), "reply")
	if status["command"] != "status" || stop["command"] != "stop" || stop["discarded"] != 0 {
		t.Fatal(status, stop)
	}
	f.restart()
	for _, got := range []row{status, stop} {
		if got["to"] != "乙方" || got["peer"] != "项目组" || !strings.HasPrefix(got["text"].(string), "群「项目组」：[codex]") {
			t.Fatal("misrouted group query", got)
		}
		confirmTextReply(f, got)
	}
	f.restart()
	f.reject(peek)
}

func TestReplyRevisionSeed(t *testing.T) {
	start := collectionStart(t, false)
	bridge := nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(start)))
	host := hostCycle(t, start, false)
	for _, source := range []*collectionFlow{bridge, host} {
		h := *source.z.history
		if h.SeedRevision != zoneRevision || len(h.Events) != 0 {
			t.Fatal("expected a new seed")
		}
		h.SeedRevision = 24
		f, err := replayConnectionHistory(t, &h)
		if err != nil || f.z.legacyV24 {
			t.Fatal(err)
		}
		inline := f.send(assistMessage("help", "/帮助"), "reply")
		f.restart()
		confirmTextReply(f, inline)
		f.restart()
		if f.z.history.SeedRevision != 24 || f.z.history.Events[0].Revision != zoneRevision || f.z.sendCount() != 0 {
			t.Fatal("new event inherited the seed revision")
		}
	}
	// A seed that already contains a queued text reply cannot
	// be downgraded to the inline-only replay path, even without events.
	start.send(assistMessage("queued", "/列表"), "reply")
	bridge = nativeStoreFlow(t, nativeFresh(t, turnsSnapshot(start)))
	host = hostCycle(t, start, false)
	for _, source := range []*collectionFlow{bridge, host} {
		h := *source.z.history
		if len(h.Events) != 0 || source.z.sendCount() != 1 {
			t.Fatal("missing queued reply in the seed")
		}
		h.SeedRevision = 24
		if _, err := replayConnectionHistory(t, &h); err == nil {
			t.Fatal("v24 seed accepted a v25 text reply index")
		}
	}
}

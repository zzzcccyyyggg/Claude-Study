package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"wscompute/wxbridge"
)

const (
	failedOutputName  = "摘要.txt"
	failedOutputBody  = "合成工作区的出件"
	failedOutputStage = "文件「摘要.txt」取下来了，但通讯区存不下（磁盘满了？），没有发"
)

// Keep these descriptions independent of the implementation. A successful
// listing followed by a failed download differs from a failed listing.
var failedOutputReasons = map[string]string{
	"not-found":   "工作区 out/ 里已经没有这个文件了",
	"too-big":     "文件太大",
	"fetch":       "文件通道出错（fetch）",
	"timeout":     "文件通道超时",
	"unreachable": "文件通道暂时不通",
	"busy":        "工作区那边正忙",
	"full":        "工作区那边的空间满了",
	"bad-hash":    "文件通道出错（bad-hash）",
}

func failedOutputRequested(code string) string {
	if code == "stage" {
		return failedOutputStage
	}
	return "没取到「摘要.txt」：" + failedOutputReasons[code] + "，稍后再发一次 /取 摘要.txt"
}

func failedOutputFixture(t *testing.T, code string) *collectionFlow {
	t.Helper()
	f := collectionStart(t, false)
	f.send(directoryPut(failedOutputName, failedOutputBody), "workspace-output")
	simulateFault(f, code)
	return f
}

// Empty digest means the content was never fetched. An empty slice means
// this version may still be picked up by the automatic poller.
func failedOutputLedger(f *collectionFlow, digests ...string) {
	f.t.Helper()
	d := f.z.outputs
	rows := d.poller.Ledger()
	if len(rows) != len(digests) {
		f.t.Fatalf("sent ledger %v, expected %d entries", rows, len(digests))
	}
	for i, entry := range rows {
		if entry.FileMeta != d.entries[failedOutputName].meta() || entry.SHA256 != digests[i] {
			f.t.Fatalf("wrong sent record %d: %v", i, entry)
		}
	}
	tree := turnsSnapshot(f)
	saved, err := wxbridge.DecodeNativeSent(tree[nativeRoot+"sent.json"])
	if err != nil || len(saved) != len(rows) {
		f.t.Fatal("inconsistent sent.json", err, saved)
	}
	for i, v := range saved {
		m := rows[i]
		if v.Name != m.Name || v.Size != m.Size || v.MTimeNS != m.ModifiedNS || v.SHA256 != m.SHA256 {
			f.t.Fatal("changed metadata in sent.json", v, m)
		}
	}
	if len(f.z.outbound.NativeGot("主控")) == 0 {
		for path := range tree {
			if strings.HasSuffix(path, "/got.json") || strings.HasPrefix(path, nativeRoot+"xfer/out/") {
				f.t.Fatalf("unexpected staged or delivered file %s", path)
			}
		}
	}
}

func failedOutputJournal(f *collectionFlow, states ...string) {
	f.t.Helper()
	data, err := f.z.fileJournals["主控"].NativeFiles()
	var rows []struct{ Dir, Name, Status string }
	if err != nil || json.Unmarshal(data, &rows) != nil || len(rows) != len(states) {
		f.t.Fatalf("unexpected private journal %s, expected %v", data, states)
	}
	for i, r := range rows {
		if r.Dir != "out" || r.Name != failedOutputName || r.Status != states[i] {
			f.t.Fatalf("unexpected private journal %s, expected %v", data, states)
		}
	}
}

func failedOutputNoFile(f *collectionFlow) {
	f.t.Helper()
	for _, p := range f.z.wechat.PeerSlots() {
		if len(f.z.outbound.NativeGot(p.Name)) != 0 {
			f.t.Fatal("failed delivery was recorded in got.json")
		}
	}
	for _, n := range f.z.dispatch.notes {
		if n.attachment != nil {
			f.t.Fatal("failed delivery staged an attachment")
		}
	}
	if len(f.z.offers) != 0 || len(f.z.claims) != 0 {
		f.t.Fatal("failed delivery created an offer or receipt")
	}
}

func failedOutputDecision(f *collectionFlow, result row, code string) {
	f.t.Helper()
	d, ok := result["file"].(wxbridge.FileDecision)
	if !ok || d.Peer != "主控" || d.Status != "failed" || d.ID != "" || result["attachment"] != nil || result["receipt"] != nil {
		f.t.Fatal("unexpected file decision", result)
	}
	if code == "list" {
		if d.Name != "" {
			f.t.Fatal("listing failure attributed to a file", d)
		}
	} else if d.Reason != code || d.Name != failedOutputName {
		f.t.Fatal("incorrect failure code or name", code, d)
	}
}

func failedOutputNotice(f *collectionFlow, request, code, text string) string {
	f.t.Helper()
	n := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if n["kind"] != "output" || n["request"] != request || n["to"] != "主控" ||
		n["attachment"] != nil || !slices.Equal(n["parts"].([]string), []string{text}) {
		f.t.Fatalf("wrong failure message %v", n)
	}
	failedOutputDecision(f, n, code)
	failedOutputNoFile(f)
	return n["id"].(string)
}

func failedOutputRecover(f *collectionFlow, previous ...string) {
	f.t.Helper()
	peek := zoneInput{Op: "dispatch-peek"}
	f.reject(peek)
	got := f.send(dispatchMsg("recover", "/取 "+failedOutputName), "reply")
	file, ok := got["attachment"].(*labFile)
	if !ok || got["to"] != "主控" || file.Name != failedOutputName || string(file.Data) != failedOutputBody {
		f.t.Fatal("could not recover the original file", got)
	}
	digest := digestFile(file.Data)
	failedOutputLedger(f, append(previous, digest)...)
	recent := f.z.outbound.NativeGot("主控")
	if len(recent) != 1 || recent[0].Name != failedOutputName || recent[0].SHA256 != digest {
		f.t.Fatal("missing or duplicated successful download", recent)
	}
	confirm := zoneInput{Op: "verify-delivery", ID: got["receipt"].(string), Delivery: []wxbridge.ChatEvidence{{
		Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}},
	}}}
	f.send(confirm, "ack")
	f.restart()
	f.reject(confirm)
	scanOutputs(f, 2)
	f.reject(peek)
	outputState(f, failedOutputName, "sent")
}

func TestOutputFailureAutomatic(t *testing.T) {
	for _, code := range []string{"not-found", "too-big", "fetch", "stage"} {
		t.Run(code, func(t *testing.T) {
			f := failedOutputFixture(t, code)
			peek := zoneInput{Op: "dispatch-peek"}
			scanOutputs(f, 1)
			f.reject(peek)
			outputState(f, failedOutputName, "pending")
			if code == "fetch" {
				for range 2 {
					scanOutputs(f, 1)
					outputState(f, failedOutputName, "retry")
					failedOutputLedger(f)
					failedOutputJournal(f)
					failedOutputNoFile(f)
					f.reject(peek)
					f.restart()
				}
			}
			scanOutputs(f, 1)
			outputState(f, failedOutputName, "failed")
			digest := ""
			text := "工作区里生成了文件「摘要.txt」，但没取下来（" + failedOutputReasons[code] + "）。稍后发 /取 摘要.txt 再试"
			if code == "stage" {
				digest = digestFile([]byte(failedOutputBody))
				text = failedOutputStage
			}
			failedOutputLedger(f, digest)
			failedOutputJournal(f, "failed")
			id := failedOutputNotice(f, "", code, text)
			f.restart()
			if failedOutputNotice(f, "", code, text) != id {
				t.Fatal("restart changed failure notice")
			}
			f.send(zoneInput{Op: "ack", ID: id}, "ack")
			simulateFault(f, "")
			scanOutputs(f, 3)
			failedOutputNoFile(f)
			failedOutputLedger(f, digest)
			failedOutputJournal(f, "failed")
			failedOutputRecover(f, digest)
			failedOutputJournal(f, "failed", "queued", "sent")
		})
	}
}

func TestOutputFailureManual(t *testing.T) {
	for _, code := range []string{"not-found", "too-big", "fetch", "timeout", "busy", "unreachable", "full", "bad-hash", "stage", "list"} {
		t.Run(code, func(t *testing.T) {
			f := failedOutputFixture(t, code)
			got := f.send(dispatchMsg("try", "/取 摘要"), "reply")
			var list row
			want := failedOutputRequested(code)
			if code == "list" {
				want = "没法看工作区 out/ 里有什么：文件通道出错（list），稍后再试"
				list = f.send(dispatchMsg("list", "/取"), "reply")
				if list["text"] != want || list["attachment"] != nil || list["receipt"] != nil {
					t.Fatal(list)
				}
				failedOutputJournal(f)
			} else {
				failedOutputJournal(f, "failed")
			}
			if got["to"] != "主控" || got["text"] != want || got["attachment"] != nil || got["receipt"] != nil {
				t.Fatal("wrong private response", got)
			}
			failedOutputDecision(f, got, code)
			failedOutputNoFile(f)
			var previous []string
			if code == "stage" {
				previous = []string{digestFile([]byte(failedOutputBody))}
			}
			failedOutputLedger(f, previous...)
			f.restart()
			id := confirmTextReply(f, got)
			if list != nil && confirmTextReply(f, list) == id {
				t.Fatal("listing and named retrieval shared a receipt")
			}
			simulateFault(f, "")
			failedOutputRecover(f, previous...)
		})
	}
}

func TestOutputFailureMention(t *testing.T) {
	for _, code := range []string{"not-found", "too-big", "fetch", "stage", "list"} {
		t.Run(code, func(t *testing.T) {
			f := failedOutputFixture(t, code)
			const answer = "已生成 data/transfer/out/摘要.txt"
			id := f.send(collectionMsg("question"), "forward")["id"].(string)
			f.send(assistCommand(id, ""), "assistant")
			f.send(assistCommand(id, answer), "assistant")
			peek := zoneInput{Op: "dispatch-peek"}
			body := f.send(peek, "outbox")
			if body["request"] != id || body["to"] != "主控" || body["attachment"] != nil ||
				!strings.Contains(strings.Join(body["parts"].([]string), ""), answer) {
				t.Fatal("lost assistant reply", body)
			}
			f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
			text := failedOutputRequested(code)
			if code == "list" {
				text = "答复里提到了 out/ 里的文件，但文件通道出错（list），没能发回来。稍后发 /取 文件名 再试"
				failedOutputJournal(f)
			} else {
				failedOutputJournal(f, "failed")
			}
			f.send(zoneInput{Op: "ack", ID: failedOutputNotice(f, id, code, text)}, "ack")
			f.restart()
			simulateFault(f, "")
			digest := digestFile([]byte(failedOutputBody))
			if code == "stage" {
				// Staging failed after a successful get. Do not let a later
				// automatic poll send that same version unintentionally.
				failedOutputLedger(f, digest)
				scanOutputs(f, 2)
				failedOutputNoFile(f)
				failedOutputRecover(f, digest)
				return
			}
			// A named request that never fetched the bytes must not mark
			// this version sent or consume any of the automatic retries.
			failedOutputLedger(f)
			scanOutputs(f, 2)
			n := f.send(peek, "notice")
			file, ok := n["attachment"].(*labFile)
			if !ok || file.Name != failedOutputName || string(file.Data) != failedOutputBody ||
				n["request"] != "" || n["to"] != "主控" {
				t.Fatal("automatic scan failed to recover", n)
			}
			f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
			failedOutputLedger(f, digest)
			scanOutputs(f, 2)
			f.reject(peek)
		})
	}
}

func TestOutputFailureAuthorization(t *testing.T) {
	f := failedOutputFixture(t, "fetch")
	peek := zoneInput{Op: "dispatch-peek"}
	scanOutputs(f, 2)
	outputState(f, failedOutputName, "retry")
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	scanOutputs(f, 4)
	f.reject(directoryOp("poll"))
	confirmUnconfiguredClaim(f, "denied", "/取 摘要.txt")
	f.restart()
	failedOutputJournal(f)
	failedOutputNoFile(f)
	f.send(zoneInput{Op: "file-link"}, "file-link")
	failedOutputLedger(f)
	scanOutputs(f, 1)
	outputState(f, failedOutputName, "retry")
	f.reject(peek)
	scanOutputs(f, 1)
	outputState(f, failedOutputName, "failed")
	text := "工作区里生成了文件「摘要.txt」，但没取下来（文件通道出错（fetch））。稍后发 /取 摘要.txt 再试"
	id := failedOutputNotice(f, "", "fetch", text)
	ack := zoneInput{Op: "ack", ID: id}
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(peek)
	f.reject(ack)
	f.restart()
	f.send(zoneInput{Op: "file-link"}, "file-link")
	if failedOutputNotice(f, "", "fetch", text) != id {
		t.Fatal("restored the wrong failed delivery")
	}
	f.send(ack, "ack")
	simulateFault(f, "")
	failedOutputRecover(f, "")
}

func TestOutputFailureStageAfterOffer(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":false}`, "")
	f.send(directoryPut(failedOutputName, failedOutputBody), "workspace-output")
	simulateFault(f, "stage")
	scanOutputs(f, 2)
	// The automatic policy runs before attempting a local write.
	offer := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	if offer["to"] != "主控" || offer["attachment"] != nil || offer["file"].(wxbridge.FileDecision).Status != "offered" {
		t.Fatal("stage fault preempted manual approval", offer)
	}
	f.send(zoneInput{Op: "ack", ID: offer["id"].(string)}, "ack")
	digest := digestFile([]byte(failedOutputBody))
	failedOutputLedger(f, digest)
	request := f.send(dispatchMsg("write", "/取 摘要.txt"), "reply")
	failedOutputDecision(f, request, "stage")
	if request["text"] != failedOutputStage {
		t.Fatal(request)
	}
	failedOutputLedger(f, digest, digest)
	failedOutputJournal(f, "offered", "failed")
	failedOutputNoFile(f)
	confirmTextReply(f, request)
	simulateFault(f, "")
	failedOutputRecover(f, digest, digest)
}

func TestOutputFailureWithdrawnContact(t *testing.T) {
	f := failedOutputFixture(t, "not-found")
	scanOutputs(f, 2)
	peek := zoneInput{Op: "dispatch-peek"}
	n := f.send(peek, "notice")
	failedOutputDecision(f, n, "not-found")
	simulateFault(f, "")
	f.send(controlRoster("乙方"), "roster")
	f.restart()
	f.reject(peek)
	f.reject(zoneInput{Op: "ack", ID: n["id"].(string)})
	other := dispatchMsg("other", "/取 摘要.txt")
	other.Message.Title = "乙方"
	if r := f.send(other, "reply"); r["attachment"] != nil || r["receipt"] != nil {
		t.Fatal("replacement contact inherited a file", r)
	}
	f.send(controlRoster("主控"), "roster")
	scanOutputs(f, 2)
	f.reject(peek)
	outputState(f, failedOutputName, "revoked")
	if r := f.send(dispatchMsg("readded", "/取 摘要.txt"), "reply"); r["attachment"] != nil || r["receipt"] != nil {
		t.Fatal("restoring a contact reactivated an old grant", r)
	}
	failedOutputNoFile(f)
}

func TestOutputFailureListTimeout(t *testing.T) {
	f := failedOutputFixture(t, "list:timeout")
	for _, invalid := range []string{"unknown", "list:", "list:stage", "list:timeout\n", "timeout:other"} {
		q := directoryOp("fault")
		q.Output.Fault = invalid
		f.reject(q)
	}
	peek := zoneInput{Op: "dispatch-peek"}
	for i, delay := range []int{10, 30} {
		scanOutputs(f, 1)
		v := f.send(directoryOp("list"), "workspace-output")
		if v["fault"] != "list:timeout" || v["failures"] != i+1 || v["next_seconds"] != delay {
			t.Fatal("wrong listing backoff", v)
		}
		f.reject(peek)
	}
	got := f.send(dispatchMsg("lookup", "/取 摘要.txt"), "reply")
	if got["text"] != "没法看工作区 out/ 里有什么：文件通道超时，稍后再试" {
		t.Fatal("wrong list failure text", got)
	}
	failedOutputDecision(f, got, "list")
	failedOutputJournal(f)
	failedOutputLedger(f)
	failedOutputNoFile(f)
	f.restart()
	confirmTextReply(f, got)
	simulateFault(f, "")
	scanOutputs(f, 2)
	f.reject(peek)
	if v := f.send(directoryOp("list"), "workspace-output"); v["failures"] != 2 || v["next_seconds"] != 10 {
		t.Fatal("clearing a fault advanced the timer", v)
	}
	scanOutputs(f, 1)
	f.reject(peek)
	if v := f.send(directoryOp("list"), "workspace-output"); v["failures"] != 0 {
		t.Fatal("successful listing did not reset backoff", v)
	}
	scanOutputs(f, 1)
	n := f.send(peek, "notice")
	file, ok := n["attachment"].(*labFile)
	if !ok || file.Name != failedOutputName || string(file.Data) != failedOutputBody || n["to"] != "主控" {
		t.Fatal("failed to resume automatic delivery", n)
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	failedOutputJournal(f, "queued", "sent")
	f.reject(peek)
}

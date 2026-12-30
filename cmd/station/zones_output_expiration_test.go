package main

import (
	"strings"
	"testing"

	"wscompute/wxbridge"
)

// Exercise the real private selector, directory read and receipt allocation.
func takeReceiptOutput(f *collectionFlow, id, body string) zoneInput {
	f.t.Helper()
	reply := f.send(dispatchMsg(id, "/取 .txt"), "reply")
	file, ok := reply["attachment"].(*labFile)
	rid, issued := reply["receipt"].(string)
	if !ok || !issued || rid == "" || reply["to"] != "主控" || file.Name != failedOutputName || string(file.Data) != body {
		f.t.Fatal("wrong delivery", reply)
	}
	outputState(f, failedOutputName, "queued")
	return zoneInput{Op: "verify-delivery", ID: rid, Delivery: []wxbridge.ChatEvidence{{
		Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}},
	}}}
}

func checkUnconfirmedOutput(f *collectionFlow, expired zoneInput) {
	f.t.Helper()
	outputState(f, failedOutputName, "unsure")
	failedOutputJournal(f, "queued", "unsure")
	if len(f.z.claims) != 0 {
		f.t.Fatal("terminal receipt survived", f.z.claims)
	}
	f.reject(expired)
	expired.Op = "drain"
	f.reject(expired)
	f.reject(zoneInput{Op: "dispatch-peek"})
}

func TestOutputReceiptExpiration(t *testing.T) {
	f := collectionStart(t, false)
	f.send(directoryPut(failedOutputName, failedOutputBody), "workspace-output")
	first := takeReceiptOutput(f, "first", failedOutputBody)
	// Ordinary migration must preserve the original receipt's timestamp.
	f.inFlush(30)
	g := hostCycle(t, f, false)
	g.send(zoneInput{Op: "advance", Mode: "offline", Days: 1}, "advanced")
	checkUnconfirmedOutput(g, first)
	listed := g.send(dispatchMsg("history", "/文件"), "reply")
	history := listed["text"].(string)
	if !strings.Contains(history, "发「摘要.txt」不确定发出去没有（0 分钟前）") ||
		strings.Count(history, "不确定发出去没有") != 1 || strings.Contains(history, "已发出") {
		t.Fatal(history)
	}
	g.restart()
	confirmTextReply(g, listed)
	scanOutputs(g, 2)
	checkUnconfirmedOutput(g, first)
	// The stale receipt cannot consume or confirm a subsequent explicit retry.
	next := takeReceiptOutput(g, "manual-retry", failedOutputBody)
	if next.ID == first.ID {
		t.Fatal("receipt identifier reused")
	}
	g.reject(first)
	g.send(next, "ack")
	g.restart()
	g.reject(next)
	outputState(g, failedOutputName, "sent")
	failedOutputJournal(g, "queued", "unsure", "queued", "sent")
}

func TestOutputReceiptExpirationSameName(t *testing.T) {
	f := collectionStart(t, false)
	f.send(directoryPut(failedOutputName, "first"), "workspace-output")
	old := takeReceiptOutput(f, "original", "first")
	f.inFlush(1)
	f.send(directoryPut(failedOutputName, "second"), "workspace-output")
	next := takeReceiptOutput(f, "replacement", "second")
	// At the first receipt's exact cutoff the second is one second younger.
	for range 23 {
		f.inFlush(3600)
	}
	f.inFlush(3598)
	if len(f.z.claims) != 2 || old.ID == next.ID {
		t.Fatal("premature expiry or reused id", f.z.claims)
	}
	f.inFlush(1)
	f.restart()
	if len(f.z.claims) != 1 || f.z.claims[0].id != next.ID {
		t.Fatal("wrong surviving receipt", f.z.claims)
	}
	f.reject(old)
	outputState(f, failedOutputName, "queued")
	f.send(next, "ack")
	f.inFlush(1)
	f.reject(old)
	f.reject(next)
	outputState(f, failedOutputName, "sent")
}

func TestOutputReceiptUnsureDirectoryRoundTrip(t *testing.T) {
	f := collectionStart(t, false)
	f.send(directoryPut(failedOutputName, failedOutputBody), "workspace-output")
	claim := takeReceiptOutput(f, "take", failedOutputBody)
	observation := zoneInput{Op: "drain", ID: claim.ID, Delivery: []wxbridge.ChatEvidence{{
		Title: "主控", Checks: []wxbridge.ChatCheck{{Cleared: true}},
	}}}
	expectDrain(f, observation, "unsure", true, 1500)
	n := deliveryIssue(f, failedOutputName)
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	checkUnconfirmedOutput(f, claim)
	tree := turnsSnapshot(f)
	for _, g := range []*collectionFlow{nativeStoreFlow(t, nativeFresh(t, tree)), hostCycle(t, f, false)} {
		g.restart()
		scanOutputs(g, 2)
		checkUnconfirmedOutput(g, claim)
		if string(turnsSnapshot(g)[nativeOutputRoot+failedOutputName]) != failedOutputBody {
			t.Fatal("directory lost unresolved file")
		}
	}
}

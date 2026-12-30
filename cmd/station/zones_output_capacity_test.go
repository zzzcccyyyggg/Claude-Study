package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"

	"wscompute/station"
	"wscompute/wxbridge"
)

// Synthetic signatures with an exact byte count exercise the same content
// classifier used for ordinary workspace publications. No decoder is needed.
func sizedPublication(name, header string, size int) zoneInput {
	q := directoryOp("put")
	q.Output.Name = name
	q.Output.Data = make([]byte, size)
	copy(q.Output.Data, header)
	q.Output.Data[size-1] = 0xff
	return q
}

func TestOutputCapacityAutomaticAndClaim(t *testing.T) {
	f := collectionStart(t, false)
	f.z.history = nil // use the live route, independently of the transcript budget
	const limit = 20 << 20
	full := sizedPublication("a.pdf", "%PDF-1.4\n", limit)
	f.send(full, "workspace-output")
	scanOutputs(f, 2)
	peek := zoneInput{Op: "dispatch-peek"}
	first := f.send(peek, "notice")
	data, ok := first["attachment"].(*labFile)
	if !ok || first["to"] != "主控" || data.Name != "a.pdf" || !bytes.Equal(data.Data, full.Output.Data) ||
		f.z.outputSpace(1, 1) || !f.z.outputSpace(1, 0) {
		t.Fatal("the last legal byte did not fit the automatic queue")
	}
	// A full data budget must still allow a confirmation-only ZIP and a
	// policy refusal, but a second automatic copy needs a retry notice.
	f.send(directoryPut("b.txt", "second"), "workspace-output")
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	if _, err := w.Create("sample.txt"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.send(directoryPut("c.zip", buf.String()), "workspace-output")
	f.send(directoryPut("d.pdf", "wrong content"), "workspace-output")
	scanOutputs(f, 2)
	outputState(f, "b.txt", "failed")
	outputState(f, "c.zip", "offered")
	outputState(f, "d.pdf", "held")
	if len(f.z.dispatch.notes) != 4 || len(f.z.outbound.NativeGot("主控")) != 1 || len(f.z.claims) != 0 {
		t.Fatal("a text notice was lost or counted as a delivered file")
	}
	// /取 hands its response to the requester directly; no new queued copy
	// is retained, and an unavailable link still forbids both routes.
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(peek)
	ack := zoneInput{Op: "ack", ID: first["id"].(string)}
	f.reject(ack)
	if denied := f.send(dispatchMsg("off", "/取 b.txt"), "drop"); denied["attachment"] != nil || denied["receipt"] != nil {
		t.Fatal("a suspended route issued a copy")
	}
	f.send(zoneInput{Op: "file-link"}, "file-link")
	got := f.send(dispatchMsg("direct", "/取 b.txt"), "reply")
	file, ok := got["attachment"].(*labFile)
	if !ok || file.Name != "b.txt" || string(file.Data) != "second" || got["to"] != "主控" || len(f.z.claims) != 1 {
		t.Fatal("missing explicit retry")
	}
	f.send(ack, "ack")
	for _, want := range []struct{ name, status, reason, part string }{
		{"b.txt", "failed", "stage", "/取 b.txt"},
		{"c.zip", "offered", "confirmation", "/取 c.zip"},
		{"d.pdf", "held", "name-ext-mismatch", "扩展名"},
	} {
		n := f.send(peek, "notice")
		d := n["file"].(wxbridge.FileDecision)
		if d.Name != want.name || d.Status != want.status || d.Reason != want.reason || d.ID != "" ||
			n["attachment"] != nil || n["receipt"] != nil || !strings.Contains(strings.Join(n["parts"].([]string), ""), want.part) {
			t.Fatal("wrong notice", d)
		}
		f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	}
	confirm := zoneInput{Op: "verify-delivery", ID: got["receipt"].(string), Delivery: []wxbridge.ChatEvidence{{
		Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}},
	}}}
	f.send(confirm, "ack")
	f.reject(confirm)
	outputState(f, "b.txt", "sent")
	scanOutputs(f, 2)
	f.reject(peek)
}

func TestOutputCapacityImageAndOffer(t *testing.T) {
	f := collectionStart(t, false)
	f.z.history = nil
	nativeConnection(f, "{\"outAuto\":false}", "")
	first := sizedPublication("a.png", "\x89PNG\r\n\x1a\n", 10<<20)
	f.send(first, "workspace-output")
	f.send(sizedPublication("b.png", "\x89PNG\r\n\x1a\n", (10<<20)+1), "workspace-output")
	simulateFault(f, "stage")
	scanOutputs(f, 2)
	peek := zoneInput{Op: "dispatch-peek"}
	for _, want := range []struct{ name, status, reason string }{
		{"a.png", "offered", "manual"},
		{"b.png", "held", "too-big"},
	} {
		n := f.send(peek, "notice")
		d := n["file"].(wxbridge.FileDecision)
		if d.Name != want.name || d.Status != want.status || d.Reason != want.reason || n["attachment"] != nil {
			t.Fatal("stage failure superseded image policy", d)
		}
		f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	}
	noFile := f.send(dispatchMsg("stage", "/取 a.png"), "reply")
	if noFile["attachment"] != nil || noFile["receipt"] != nil || noFile["file"].(wxbridge.FileDecision).Reason != "stage" {
		t.Fatal("stage failure handed out a copy")
	}
	simulateFault(f, "")
	got := f.send(dispatchMsg("retry", "/取 a.png"), "reply")
	if got["file"].(wxbridge.FileDecision).Media != "image" || !bytes.Equal(got["attachment"].(*labFile).Data, first.Output.Data) {
		t.Fatal("retried image changed")
	}
	f.send(controlRoster("另一位"), "roster")
	f.send(controlRoster("主控"), "roster")
	if denied := f.send(dispatchMsg("readded", "/取 a.png"), "reply"); denied["attachment"] != nil || denied["receipt"] != nil || len(f.z.claims) != 0 {
		t.Fatal("re-added contact inherited a receipt")
	}
}

func TestOutputCapacityReplay(t *testing.T) {
	f := collectionStart(t, false)
	f.z.legacyOutputCapacity = true
	for i := range 8 {
		f.send(sizedPublication(fmt.Sprintf("%d.pdf", i), "%PDF-1.4\n", station.InlineBytes), "workspace-output")
	}
	scanOutputs(f, 3)
	if len(f.z.dispatch.notes) != 8 || f.z.outputSpace(1, 1) {
		t.Fatal("old 2 MiB queue not full")
	}
	f.send(directoryPut("0.pdf", "%PDF-replacement"), "workspace-output")
	scanOutputs(f, 2)
	outputState(f, "0.pdf", "waiting")
	for i := range f.z.history.Events {
		f.z.history.Events[i].Revision = 18
	}
	f.restart()
	outputState(f, "0.pdf", "waiting")
	if f.z.legacyOutputCapacity || !f.z.outputSpace(1, 1) {
		t.Fatal("stale legacy capacity after cold replay")
	}
	scanOutputs(f, 1)
	outputState(f, "0.pdf", "queued")
	f.restart()
	if len(f.z.dispatch.notes) != 9 || string(f.z.dispatch.notes[8].attachment.Data) != "%PDF-replacement" {
		t.Fatal("mixed replay lost a version")
	}
	first := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	f.send(zoneInput{Op: "ack", ID: first["id"].(string)}, "ack")
	outputState(f, "0.pdf", "queued")
}

func TestOutputCapacityMention(t *testing.T) {
	f := collectionStart(t, false)
	f.z.history = nil
	f.send(sizedPublication("a.pdf", "%PDF-1.4\n", 20<<20), "workspace-output")
	scanOutputs(f, 2)
	f.send(directoryPut(failedOutputName, failedOutputBody), "workspace-output")
	id := f.send(collectionMsg("mention"), "forward")["id"].(string)
	f.send(assistCommand(id, ""), "assistant")
	f.send(assistCommand(id, "见 data/transfer/out/"+failedOutputName), "assistant")
	peek := zoneInput{Op: "dispatch-peek"}
	first := f.send(peek, "notice")
	if first["attachment"].(*labFile).Name != "a.pdf" {
		t.Fatal("original staged file displaced")
	}
	f.send(zoneInput{Op: "ack", ID: first["id"].(string)}, "ack")
	body := f.send(peek, "outbox")
	if body["request"] != id || body["attachment"] != nil {
		t.Fatal("lost the original answer")
	}
	f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
	n := f.send(peek, "notice")
	failedOutputDecision(f, n, "stage")
	if n["request"] != id || !strings.Contains(strings.Join(n["parts"].([]string), ""), "/取 "+failedOutputName) {
		t.Fatal("mention lost its retry hint")
	}
	f.send(zoneInput{Op: "ack", ID: n["id"].(string)}, "ack")
	scanOutputs(f, 2)
	f.reject(peek)
	outputState(f, failedOutputName, "failed")
}

func TestOutputCapacityMentionPendingClaim(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, "{\"outAuto\":false}", "")
	f.send(directoryPut(failedOutputName, failedOutputBody), "workspace-output")
	claim := takeReceiptOutput(f, "direct", failedOutputBody)
	id := f.send(collectionMsg("mention"), "forward")["id"].(string)
	f.send(assistCommand(id, ""), "assistant")
	f.send(assistCommand(id, "见 data/transfer/out/"+failedOutputName), "assistant")
	peek := zoneInput{Op: "dispatch-peek"}
	body := f.send(peek, "outbox")
	f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
	f.reject(peek)
	outputState(f, failedOutputName, "queued")
	// A reminder after the duplicate window is an offer, not a new
	// delivery. It must not break the binding of the first claim either.
	f.inFlush(601)
	id = f.send(collectionMsg("later"), "forward")["id"].(string)
	f.send(assistCommand(id, ""), "assistant")
	f.send(assistCommand(id, "见 data/transfer/out/"+failedOutputName), "assistant")
	body = f.send(peek, "outbox")
	f.send(zoneInput{Op: "ack", ID: body["id"].(string)}, "ack")
	offer := f.send(peek, "notice")
	if offer["file"].(wxbridge.FileDecision).Status != "offered" || offer["attachment"] != nil {
		t.Fatal("manual approval was lost")
	}
	f.send(zoneInput{Op: "ack", ID: offer["id"].(string)}, "ack")
	outputState(f, failedOutputName, "queued")
	g := hostCycle(t, f, false)
	g.send(claim, "ack")
	g.reject(claim)
	outputState(g, failedOutputName, "sent")
}

func TestOutputCapacityNoticeSlots(t *testing.T) {
	f := collectionStart(t, false)
	f.z.history = nil
	for range 256 {
		f.z.outputNote("", wxbridge.FileDecision{Peer: "主控", Status: "failed"}, "稍后再试", nil)
	}
	f.send(directoryPut("hello.txt", "hello"), "workspace-output")
	scanOutputs(f, 2)
	outputState(f, "hello.txt", "waiting")
	if len(f.z.outputs.poller.Ledger()) != 0 || len(f.z.outbound.NativeGot("主控")) != 0 || len(f.z.dispatch.notes) != 256 {
		t.Fatal("notice saturation consumed a pending file")
	}
	first := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	f.send(zoneInput{Op: "ack", ID: first["id"].(string)}, "ack")
	scanOutputs(f, 1)
	outputState(f, "hello.txt", "queued")
	last := f.z.dispatch.notes[255]
	if last.attachment == nil || last.attachment.Name != "hello.txt" || string(last.attachment.Data) != "hello" {
		t.Fatal("newly available last slot was not filled")
	}
}

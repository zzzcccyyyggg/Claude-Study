package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"wscompute/station"
	"wscompute/wxbridge"
)

func TestOutputBudgetHistory(t *testing.T) {
	f := collectionStart(t, false)
	q := directoryPut("明细.csv", strings.Repeat("1,2\n", 800000))
	h := f.z.history
	// This publication alone expands past the 4 MiB metadata envelope.
	f.send(q, "workspace-output")
	n := len(q.Output.Data)
	encoded := base64.StdEncoding.EncodedLen(n)
	used := h.used
	if encoded <= historyLimit || used <= 0 || used > 4096 || h.outputBytes != n || h.encodedOutputs != encoded {
		t.Fatal(used, h.outputBytes, h.encodedOutputs)
	}
	raw, err := json.Marshal(h.Events[0])
	if err != nil || len(raw)+1 != used+encoded {
		t.Fatal("miscounted event")
	}
	f.restart()
	h = f.z.history
	if used != h.used || h.outputBytes != n || h.encodedOutputs != encoded || !bytes.Equal(h.Events[0].Request.Output.Data, q.Output.Data) {
		t.Fatal("different restored budget or bytes")
	}
	outputState(f, q.Output.Name, "pending")
	h.Events[0].Revision = 18
	snap, err := h.checkpoint()
	if err != nil {
		t.Fatal(err)
	}
	if z, err := restoreZones(t.Context(), snap["snapshot"].([]byte)); err == nil {
		z.close()
		t.Fatal("downgraded large event")
	}
}

func TestOutputBudgetLimits(t *testing.T) {
	f := collectionStart(t, false)
	q := directoryPut("a.txt", strings.Repeat("7", station.InlineBytes+1))
	h := f.z.history
	h.outputBytes = outputPayloadLimit - len(q.Output.Data)
	if _, ok := f.z.eventBudget(q); !ok {
		t.Fatal("exact size rejected")
	}
	h.outputBytes++
	if _, ok := f.z.eventBudget(q); ok {
		t.Fatal("body budget exceeded")
	}
	h.outputBytes = 0
	h.used = historyLimit - 256
	if _, ok := f.z.eventBudget(q); ok {
		t.Fatal("metadata overflow")
	}
	h.used = 0
	small := directoryPut("small.txt", strings.Repeat("7", station.InlineBytes))
	cost, n, ok := h.recordCost(zoneRecord{Request: small, Revision: 18})
	if !ok || cost <= station.InlineBytes || n != 0 {
		t.Fatal("wrong small-file accounting")
	}
	if !q.fitsLine((512<<10)+base64.StdEncoding.EncodedLen(len(q.Output.Data)), historyLimit) ||
		q.fitsLine((512<<10)+base64.StdEncoding.EncodedLen(len(q.Output.Data))+1, historyLimit) ||
		directoryOp("list").fitsLine((512<<10)+1, historyLimit) {
		t.Fatal("event bound")
	}
	q.Output.Action = "list"
	if q.fitsLine(900000, historyLimit) {
		t.Fatal("non-publication bypass")
	}
}

func TestOutputBudgetSeed(t *testing.T) {
	body := bytes.Repeat([]byte("1"), 2<<20)
	stage := ".wxbridge/xfer/out/0123456789ab/a.txt"
	data := wxbridge.BridgeTree{"data/transfer/out/a.txt": body, stage: body}
	h := &zoneHistory{Bridge: &bridgeSeed{Files: data}, SeedRevision: zoneRevision}
	if !h.chargeSeed() || h.used > 1024 || h.outputBytes != len(body) || h.encodedOutputs != 2*base64.StdEncoding.EncodedLen(len(body)) {
		t.Fatal("expected separate directory and queued copies", h.used, h.outputBytes, h.encodedOutputs)
	}
	delete(data, stage)
	delete(data, "data/transfer/out/a.txt")
	data["data/transfer/in/a.txt"], data["sample.json"] = body, body
	if h.chargeSeed() {
		t.Fatal("large ordinary inputs counted as publications")
	}
}

func TestOutputBudgetGuard(t *testing.T) {
	// A publication just over the delivery limit still needs whole-file
	// inspection. The last label, including a Unicode value, must be seen.
	body := bytes.Repeat([]byte("#"), outputStageLimit+1)
	if restrictedWorkspaceOutput("a.txt", body) || !restrictedAttachment("a.txt", body) {
		t.Fatal("delivery limit changed")
	}
	copy(body[len(body)-40:], "\n密码为合成样本")
	if !restrictedWorkspaceOutput("a.txt", body) {
		t.Fatal("unscreened suffix")
	}
	body[len(body)-1] = 0
	if !restrictedWorkspaceOutput("a.txt", body) {
		t.Fatal("malformed document")
	}
}

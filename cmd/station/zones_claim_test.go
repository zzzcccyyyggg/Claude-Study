package main

import (
	"strings"
	"testing"
	"wscompute/wxbridge"
)

func TestFileClaimReceiptRestartAndRevocation(t *testing.T) {
	f := collectionStart(t, false)
	file := collectionMsg("doc")
	file.Message.Text = ""
	file.Message.Attachment = &wxbridge.Attachment{Name: "说明.txt", Data: []byte("hello")}
	f.send(file, "buffer")
	f.send(dispatchMsg("caption", "把文件打包"), "buffer")
	wait := f.send(zoneInput{Op: "advance", Seconds: 30, Mode: "unread"}, "flushed")
	if len(wait["items"].([]row)) != 0 {
		t.Fatal(wait)
	}
	flushed := f.send(zoneInput{Op: "advance", Seconds: 30, Mode: "unread"}, "flushed")["items"].([]row)
	if len(flushed) != 1 || flushed[0]["action"] != "forward" {
		t.Fatal(flushed)
	}
	id := flushed[0]["id"].(string)
	f.send(zoneInput{Op: "act", ID: id, Task: "ZIP打包"}, "completed")
	f.send(zoneInput{Op: "advance", Seconds: 3}, "flushed")
	out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	offer := out["file"].(wxbridge.FileDecision)
	if offer.Status != "offered" {
		t.Fatal(offer)
	}
	f.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
	audit := f.send(dispatchMsg("first", "/文件"), "reply")["text"].(string)
	if !strings.Contains(audit, "等你 /取") || !strings.Contains(audit, "已交给智能体") {
		t.Fatal(audit)
	}
	listing := f.send(dispatchMsg("offers", "/取"), "reply")["text"].(string)
	if !strings.Contains(listing, offer.Name) || strings.Contains(listing, "已交给智能体") {
		t.Fatal(listing)
	}
	claim := f.send(dispatchMsg("get", "/取 "+offer.Name), "reply")
	receipt := claim["receipt"].(string)
	f.reject(zoneInput{Op: "ack", ID: receipt})
	q := zoneInput{Op: "verify-delivery", ID: receipt, Delivery: []wxbridge.ChatEvidence{{Title: "项目组", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}}}}}
	f.send(q, "unconfirmed")
	q.Delivery[0].Title = "主控"
	f.send(zoneInput{Op: "file-unlink"}, "file-unlink")
	f.reject(q)
	f.restart()
	f.send(zoneInput{Op: "file-link"}, "file-link")
	f.send(q, "ack")
	f.reject(q)
	f.restart()
	f.reject(q)
	now := f.send(dispatchMsg("history", "/文件"), "reply")["text"].(string)
	if !strings.Contains(now, "已发出") || !strings.Contains(now, "排着发") {
		t.Fatal(now)
	}
	if get := f.send(dispatchMsg("again", "/取 "+offer.Name), "reply"); get["attachment"] != nil {
		t.Fatal(get)
	}
	f.send(controlRoster("另一位"), "roster")
	f.send(controlRoster("主控"), "roster")
	if fresh := f.send(dispatchMsg("fresh", "/文件"), "reply")["text"].(string); strings.Contains(fresh, offer.Name) {
		t.Fatal(fresh)
	}
	f.restart()
}

func TestReplyDeliveryClaimExpiry(t *testing.T) {
	f := collectionStart(t, false)
	nativeConnection(f, `{"outAuto":false}`, "")
	sent, _, dir := assistantFolderUnpack(f, "codex", "甲")
	q := multiGetInput(sent, dir+"/另一份.txt", dir+"/子目录/汇总.txt")
	f.send(q, "pc-get")
	finishGet(f, q.ID)
	out := f.send(zoneInput{Op: "dispatch-peek"}, "outbox")
	f.send(zoneInput{Op: "ack", ID: out["id"].(string)}, "ack")
	other := f.send(zoneInput{Op: "dispatch-peek"}, "notice")
	f.send(zoneInput{Op: "ack", ID: other["id"].(string)}, "ack")
	f.send(zoneInput{Op: "advance", Seconds: 3600}, "flushed")
	r := f.send(dispatchMsg("get", "/取 汇总.txt"), "reply")
	id := r["receipt"].(string)
	f.restart()
	if !f.z.stationNameReserved("汇总.TXT", true) {
		t.Fatal("lost the pending station filename")
	}
	f.reject(zoneInput{Op: "workspace-output", Output: &outputInput{Action: "put", Name: "汇总.txt", Data: []byte("new")}})
	for range 23 {
		f.send(zoneInput{Op: "advance", Seconds: 3600}, "flushed")
	}
	if len(f.z.claims) != 1 || f.z.claims[0].retry != nil || f.z.stationNameReserved("汇总.TXT", true) {
		t.Fatal("expired source still held or receipt discarded")
	}
	f.restart()
	uncertain := zoneInput{Op: "drain", ID: id, Delivery: []wxbridge.ChatEvidence{{Title: "主控", Checks: []wxbridge.ChatCheck{{Cleared: true}}}}}
	expectDrain(f, uncertain, "unsure", true, 1500)
	n := deliveryIssue(f, "原领取项已不可用")
	if strings.Contains(n["parts"].([]string)[0], "/取") || len(f.z.offers) != 0 {
		t.Fatal("expired offer advertised")
	}
	f.reject(uncertain)
}

func TestClaimRejectedAfterExpiryAndAllocationChange(t *testing.T) {
	f := startZoneFlow(t)
	id := f.z.registerClaim("主控", "demo.txt", "file-1")
	q := zoneInput{Op: "verify-delivery", ID: id, Delivery: []wxbridge.ChatEvidence{{Title: "主控", Checks: []wxbridge.ChatCheck{{Changed: true, Cleared: true}}}}}
	for range 24 {
		f.advance(3600)
	}
	f.refuse(q)
	if len(f.z.claims) != 0 {
		t.Fatal(f.z.claims)
	}
	f.z.allocation++
	if f.z.registerClaim("主控", "demo.txt", "file-1") == id {
		t.Fatal("allocation collision")
	}
	f.refuse(q)
}
